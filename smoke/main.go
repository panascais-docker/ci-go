package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
)

func compress(input []byte) []byte {
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(input); err != nil {
		panic(err)
	}

	if err := writer.Close(); err != nil {
		panic(err)
	}

	return buffer.Bytes()
}

func main() {
	fmt.Printf("%x\n", sha256.Sum256(compress([]byte("ci-go"))))
}
