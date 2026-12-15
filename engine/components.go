package engine

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// A Component is a pinned archive the engine downloads and runs itself, so a
// machine without a GPU or any AI server can still offer speech and
// transcription. Every archive is checked against its SHA-256 before it is
// unpacked, and nothing is unpacked outside its own folder.
type Component struct {
	Name   string // folder under <home>/components
	URL    string
	SHA256 string
	MB     int64             // download size, for the setup message
	Keep   func(string) bool // which paths inside the archive to keep; nil keeps all
	File   string            // a single file, not an archive: saved under this name
}

const sherpaVersion = "v2.0.4"

// sherpaBuilds are sherpa-onnx's CPU builds (Apache-2.0), one per platform.
var sherpaBuilds = map[string][2]string{
	"linux/amd64":   {"linux-x64-shared", "941e4d2617bd6cc7a57c0b5db13d1066cecaf1972c500e885bbfd754d441f4d0"},
	"linux/arm64":   {"linux-aarch64-shared-cpu", "e17a7c8a8871863f7d6ea5521d33b1ac9700dbf5ee131772834fbe17a1eced4e"},
	"darwin/arm64":  {"osx-arm64-shared", "c90764fa60b1a9df34e67e2770a41d1f55e7e412c0f8a38cf43415b5ab8e028e"},
	"darwin/amd64":  {"osx-universal2-shared", "b1bc569a86bedb086561a3545eade4516387938b76c5ad28bbff092e61812e2a"},
	"windows/amd64": {"win-x64-shared-MT-Release", "111d4a471e049b65137bef589837f4fdcab4d4732cc4e4a7f2412f16063d41bc"},
	"windows/arm64": {"win-arm64-shared-MT-Release", "3d47e4be9a235fbee895c3e0ab066480bcca29cde768acd9609645ddf51259a1"},
}

// SherpaRuntime is the sherpa-onnx build for this machine, or false if there
// is none.
func SherpaRuntime() (Component, bool) {
	b, ok := sherpaBuilds[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return Component{}, false
	}
	return Component{
		Name:   "sherpa-onnx-" + sherpaVersion,
		URL:    fmt.Sprintf("https://github.com/k2-fsa/sherpa-onnx/releases/download/%s/sherpa-onnx-%s-%s.tar.bz2", sherpaVersion, sherpaVersion, b[0]),
		SHA256: b[1],
		MB:     45,
		// Only the two programs the engine runs, and the libraries they load.
		Keep: func(p string) bool {
			base := strings.TrimSuffix(filepath.Base(p), ".exe")
			return strings.HasPrefix(p, "lib/") || base == "sherpa-onnx-offline-tts" || base == "sherpa-onnx-vad-with-offline-asr" ||
				(strings.HasPrefix(p, "bin/") && (strings.HasSuffix(p, ".dll") || strings.HasSuffix(p, ".dylib")))
		},
	}, true
}

// SpeechModel is Supertonic 3 (MIT code, OpenRAIL-M weights): 31 languages,
// ten voices, fast on a CPU.
var SpeechModel = Component{
	Name:   "supertonic-3-int8",
	URL:    "https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/sherpa-onnx-supertonic-3-tts-int8-2026-05-11.tar.bz2",
	SHA256: "82fa96f91c4ef8abaae3a14a3f4153facf88bed821d1f7331cec2700f432c427",
	MB:     123,
}

// TranscribeModel is OpenAI Whisper small (MIT), multilingual, the int8
// files only.
var TranscribeModel = Component{
	Name:   "whisper-small-int8",
	URL:    "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-whisper-small.tar.bz2",
	SHA256: whisperSmallSHA256,
	MB:     610,
	Keep: func(p string) bool {
		return strings.HasSuffix(p, ".int8.onnx") || strings.HasSuffix(p, "tokens.txt") || strings.EqualFold(filepath.Base(p), "LICENSE")
	},
}

// VADModel is Silero VAD (MIT), which splits a long recording at pauses so
// Whisper hears it 30 seconds at a time.
var VADModel = Component{
	Name:   "silero-vad",
	URL:    "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx",
	SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6",
	MB:     1,
	File:   "silero_vad.onnx",
}

// Ensure downloads and unpacks c into <home>/components/<name> unless it is
// already there, and returns that folder.
func Ensure(home string, c Component, say func(string)) (string, error) {
	dir := filepath.Join(home, "components", c.Name)
	if mark, err := os.ReadFile(filepath.Join(dir, ".sha256")); err == nil && strings.TrimSpace(string(mark)) == c.SHA256 {
		return dir, nil
	}
	say(fmt.Sprintf("Downloading %s (about %d MB)...", c.Name, c.MB))
	tmp, err := os.CreateTemp(filepath.Join(home), "download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	client := &http.Client{Timeout: 60 * time.Minute}
	resp, err := client.Get(c.URL)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", c.Name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("download %s: %s", c.Name, resp.Status)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		return "", fmt.Errorf("download %s: %w", c.Name, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != c.SHA256 {
		return "", fmt.Errorf("%s: checksum does not match (got %s); not installing it", c.Name, got)
	}
	if _, err := tmp.Seek(0, 0); err != nil {
		return "", err
	}
	staging := dir + ".new"
	os.RemoveAll(staging)
	if c.File != "" {
		err = os.MkdirAll(staging, 0o755)
		if err == nil {
			var f *os.File
			if f, err = os.Create(filepath.Join(staging, c.File)); err == nil {
				_, err = io.Copy(f, tmp)
				f.Close()
			}
		}
	} else if strings.HasSuffix(c.URL, ".zip") {
		err = unzipTo(tmp, staging, c.Keep)
	} else if strings.HasSuffix(c.URL, ".tar.gz") || strings.HasSuffix(c.URL, ".tgz") {
		var gz *gzip.Reader
		if gz, err = gzip.NewReader(tmp); err == nil {
			err = untar(gz, staging, c.Keep)
		}
	} else {
		err = untar(bzip2.NewReader(tmp), staging, c.Keep)
	}
	if err != nil {
		os.RemoveAll(staging)
		return "", fmt.Errorf("unpack %s: %w", c.Name, err)
	}
	if err := os.WriteFile(filepath.Join(staging, ".sha256"), []byte(c.SHA256+"\n"), 0o644); err != nil {
		return "", err
	}
	os.RemoveAll(dir)
	if err := os.Rename(staging, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// untar unpacks a tar stream into dir, dropping the archive's top folder.
// Paths that would leave dir are refused; links must stay inside it.
func untar(r io.Reader, dir string, keep func(string) bool) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		name := filepath.ToSlash(h.Name)
		if i := strings.Index(name, "/"); i >= 0 {
			name = name[i+1:]
		} else {
			continue // the top folder itself
		}
		if name == "" || (keep != nil && h.Typeflag != tar.TypeDir && !keep(name)) {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q in archive", h.Name)
		}
		target := filepath.Join(dir, clean)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, io.LimitReader(tr, 4<<30))
			f.Close()
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			link := filepath.Clean(filepath.Join(filepath.Dir(clean), filepath.FromSlash(h.Linkname)))
			if filepath.IsAbs(h.Linkname) || link == ".." || strings.HasPrefix(link, ".."+string(filepath.Separator)) {
				return fmt.Errorf("unsafe link %q in archive", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			os.Remove(target)
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
		}
	}
}

// unzipTo unpacks a zip into dir, dropping a single top folder if there is
// one, with the same path checks as untar.
func unzipTo(f *os.File, dir string, keep func(string) bool) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return err
	}
	top := ""
	for _, z := range zr.File {
		first := strings.SplitN(filepath.ToSlash(z.Name), "/", 2)[0]
		if top == "" {
			top = first
		} else if top != first || !strings.Contains(z.Name, "/") {
			top = "\x00"
		}
	}
	for _, z := range zr.File {
		name := filepath.ToSlash(z.Name)
		if top != "\x00" {
			name = strings.TrimPrefix(strings.TrimPrefix(name, top), "/")
		}
		if name == "" || z.FileInfo().IsDir() || (keep != nil && !keep(name)) {
			continue
		}
		clean := filepath.Clean(filepath.FromSlash(name))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe path %q in archive", z.Name)
		}
		target := filepath.Join(dir, clean)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := z.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err == nil {
			_, err = io.Copy(out, io.LimitReader(rc, 4<<30))
			out.Close()
		}
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// llamaBuilds are llama.cpp's CPU builds (MIT), pinned.
const llamaVersion = "b12814"

var llamaBuilds = map[string][2]string{
	"linux/amd64":   {"ubuntu-x64.tar.gz", "c1d9820582e612c48b7842b6f85c1fec44000d012eab98d8b7afcc391768432b"},
	"linux/arm64":   {"ubuntu-arm64.tar.gz", "8cdd76c27c9d89d80d30dd7059c23718f2c6432df0ea540adb2acf22c6f38446"},
	"darwin/arm64":  {"macos-arm64.tar.gz", "14102b92ecea4d8216970d6d1422f9a74b33168b5a3dbe5746e05cb58e9702de"},
	"darwin/amd64":  {"macos-x64.tar.gz", "1cfa4ec6a209c4e67c04ff31034e371a5558b1ee76be41c13aa2795072942ba9"},
	"windows/amd64": {"win-cpu-x64.zip", "96ad6aa09e6549694509748b279e77f009153015f40e9bd502b4564030bbc9af"},
	"windows/arm64": {"win-cpu-arm64.zip", "c9de0aa578fc5d8811059f1ff27b4a78685e4f17ab1636a8ae3d85e7526da9ed"},
}

// LlamaRuntime is llama.cpp's server for this machine, or false.
func LlamaRuntime() (Component, bool) {
	b, ok := llamaBuilds[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		return Component{}, false
	}
	return Component{
		Name:   "llama.cpp-" + llamaVersion,
		URL:    fmt.Sprintf("https://github.com/ggml-org/llama.cpp/releases/download/%s/llama-%s-bin-%s", llamaVersion, llamaVersion, b[0]),
		SHA256: b[1],
		MB:     25,
		Keep: func(p string) bool {
			base := strings.TrimSuffix(filepath.Base(p), ".exe")
			return base == "llama-server" || strings.HasSuffix(p, ".so") || strings.Contains(p, ".so.") ||
				strings.HasSuffix(p, ".dll") || strings.HasSuffix(p, ".dylib") || strings.HasSuffix(p, ".metal")
		},
	}, true
}

// TextModelSmall is Qwen3 1.7B (Apache-2.0), the text model a machine gets
// when it runs none of its own.
var TextModelSmall = Component{
	Name:   "qwen3-1.7b-q8",
	URL:    "https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/resolve/90862c4b9d2787eaed51d12237eafdfe7c5f6077/Qwen3-1.7B-Q8_0.gguf",
	SHA256: "061b54daade076b5d3362dac252678d17da8c68f07560be70818cace6590cb1a",
	MB:     1750,
	File:   "model.gguf",
}
