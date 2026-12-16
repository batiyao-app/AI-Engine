// Command release-sign signs a release's SHA256SUMS with Batiyao's release
// key, writing SHA256SUMS.sig. Only Batiyao runs it; the key's seed is never
// in this repository.
//
//	release-sign -seed /path/to/seed -tag v0.13.0 -sums SHA256SUMS -out SHA256SUMS.sig
//	release-sign -verify -tag v0.13.0 -sums SHA256SUMS -sig SHA256SUMS.sig
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/batiyao-app/AI-Engine/protocol"
)

func main() {
	seedPath := flag.String("seed", "", "the release key's 32-byte seed file")
	tag := flag.String("tag", "", "the release tag, e.g. v0.13.0")
	sumsPath := flag.String("sums", "SHA256SUMS", "the release's SHA256SUMS")
	out := flag.String("out", "SHA256SUMS.sig", "where to write the signature")
	verify := flag.Bool("verify", false, "check -sig against the key pinned in the engine instead of signing")
	sigPath := flag.String("sig", "SHA256SUMS.sig", "the signature to check with -verify")
	flag.Parse()
	sums, err := os.ReadFile(*sumsPath)
	if err != nil {
		fail(err)
	}
	if *verify {
		sig, err := os.ReadFile(*sigPath)
		if err != nil {
			fail(err)
		}
		files, err := protocol.VerifyRelease(protocol.ReleaseKey, *tag, sums, sig)
		if err != nil {
			fail(err)
		}
		fmt.Printf("%s: signed by Batiyao (%d files)\n", *tag, len(files))
		return
	}
	seed, err := os.ReadFile(*seedPath)
	if err != nil {
		fail(err)
	}
	s, err := protocol.NewReleaseSigner(seed)
	if err != nil {
		fail(err)
	}
	if !bytes.Equal(s.PublicKey().Ed25519, protocol.ReleaseKey.Ed25519) {
		fail(fmt.Errorf("this seed is not the key pinned in the engine"))
	}
	if _, err := protocol.ParseSums(sums); err != nil {
		fail(err)
	}
	sr, err := s.Sign(*tag, sums)
	if err != nil {
		fail(err)
	}
	b, _ := json.Marshal(sr)
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		fail(err)
	}
	fmt.Printf("signed %s -> %s\n", *tag, *out)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "release-sign:", err)
	os.Exit(1)
}
