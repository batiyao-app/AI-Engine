package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

// Server, 2026-12-22 (Tool Spec 1.10): Batiyao gets the files a supplier's
// card names through the engine, never from URLs. The engine reads the
// MCP resource, checks it against the card and sends it signed; it serves
// nothing the card doesn't name, and nothing that doesn't match.
func TestFileFrame(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var img bytes.Buffer
	_ = jpeg.Encode(&img, image.NewRGBA(image.Rect(0, 0, 16, 16)), nil)
	file := filepath.Join(t.TempDir(), "cover.jpg")
	if err := os.WriteFile(file, img.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BATIYAO_TEST_STDIO_MCP", "1")
	t.Setenv("BATIYAO_TEST_FILE", file)

	sum := sha256.Sum256(img.Bytes())
	hash := hex.EncodeToString(sum[:])
	card := func(bytes int, sha string) json.RawMessage {
		raw, err := os.ReadFile("../spec/v1/samples/templates/valid/kite-festival.card.json")
		if err != nil {
			t.Fatal(err)
		}
		var c map[string]any
		_ = json.Unmarshal(raw, &c)
		c["cover"] = map[string]any{"file": "cover.jpg", "mime_type": "image/jpeg", "bytes": bytes, "sha256": sha}
		b, _ := json.Marshal(c)
		return b
	}
	ask := func(c json.RawMessage, name string) protocol.Frame {
		e, tool := engineWith(t, MCPServer{Name: "p", Command: []string{exe}}, "")
		tool.Kind, tool.Template = spec.TemplateKind, c
		e.byID[tool.ID()] = tool
		var got protocol.Frame
		e.file(context.Background(), protocol.Frame{Type: protocol.FrameFile, ID: "f1", Tool: tool.ID(), Name: name}, func(f protocol.Frame) error { got = f; return nil })
		if got.Type != protocol.FrameFile || got.ID != "f1" || got.Name != name {
			t.Fatalf("answer %+v", got)
		}
		if got.Error == nil {
			if err := protocol.Verify(e.signer.PublicKey(), protocol.PurposeFile, protocol.FileMessage("f1", tool.ID(), name, got.SHA256), *got.Signature); err != nil {
				t.Errorf("signature: %v", err)
			}
		}
		return got
	}

	got := ask(card(img.Len(), hash), "cover.jpg")
	if got.Error != nil || !bytes.Equal(got.Data, img.Bytes()) || got.SHA256 != hash || got.MimeType != "image/jpeg" {
		t.Errorf("the cover: error %s, %d bytes, sha256 %s, type %s", got.Error, len(got.Data), got.SHA256, got.MimeType)
	}
	for _, c := range []struct {
		name, card string
		raw        json.RawMessage
	}{
		{"preview.mp4", "", card(img.Len(), hash)},              // the card names it, but the tool doesn't serve it
		{"secrets.txt", "names no file", card(img.Len(), hash)}, // not on the card: never read
		{"cover.jpg", "", card(img.Len()+1, hash)},              // the size differs from the card's
		{"cover.jpg", "", card(img.Len(), strings.Repeat("0", 64))},
	} {
		got := ask(c.raw, c.name)
		if got.Error == nil || got.Data != nil {
			t.Errorf("%s: served", c.name)
		} else if c.card != "" && !strings.Contains(string(got.Error), c.card) {
			t.Errorf("%s: %s", c.name, got.Error)
		}
	}
}
