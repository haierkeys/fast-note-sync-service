package util

import (
	"testing"
)

func TestHashConsistency(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"ASCII", "Hello", "69609650"},
		{"Unicode", "你好", "652829"},
		{"Complex", "Fast Note Sync 🚀", "475362430"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EncodeHash32(tt.input)
			if got != tt.expected {
				t.Errorf("EncodeHash32(%q) = %v, want %v", tt.input, got, tt.expected)
			}
		})
	}
}

func TestHashBytesConsistency(t *testing.T) {
	tests := []struct {
		name     string
		input    []byte
		expected string
	}{
		{"Binary1", []byte{0x48, 0x65, 0x6c, 0x6c, 0x6f}, "69609650"}, // "Hello" as bytes
		{"Binary2", []byte{0xff, 0x00, 0xaa, 0x55}, "7602060"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EncodeHash32Bytes(tt.input)
			if got != tt.expected {
				t.Errorf("EncodeHash32Bytes(%v) = %v, want %v", tt.name, got, tt.expected)
			}
		})
	}

	t.Run("LargeData", func(t *testing.T) {
		// Simulate 20MB data (above 10MB threshold)
		size := 20 * 1024 * 1024
		data := make([]byte, size)
		// Three slices of zeros still hash to zero. The middle byte must be sampled.
		if got := EncodeHash32Bytes(data); got != "0" {
			t.Fatalf("zero buffer hash = %s", got)
		}
		data[size/2] = 1
		if got := EncodeHash32Bytes(data); got == "0" {
			t.Fatal("content change in middle sample was ignored")
		}
	})
}
