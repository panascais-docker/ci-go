package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	reader, err := gzip.NewReader(bytes.NewReader(compress([]byte("ci-go"))))
	if err != nil {
		t.Fatal(err)
	}

	decompressed, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}

	if string(decompressed) != "ci-go" {
		t.Errorf("round trip = %q, expected %q", decompressed, "ci-go")
	}
}
