//go:build sonic

// Optional Sonic JSON implementation (opt-in via `-tags sonic`).
// Note: Sonic preserves invalid UTF-8 bytes verbatim, which may cause gws to reject text frames.
// 可选的 Sonic JSON 实现（需通过 `-tags sonic` 显式启用）。
// 注意：Sonic 会原样保留非法 UTF-8 字节，可能导致 gws 拒绝 text frame 并断连。
package json

import (
	"io"

	"github.com/bytedance/sonic"
)

var (
	// Marshal wraps sonic.Marshal
	// Marshal 包装了 sonic.Marshal
	Marshal = sonic.Marshal
	// Unmarshal wraps sonic.Unmarshal
	// Unmarshal 包装了 sonic.Unmarshal
	Unmarshal = sonic.Unmarshal
	// ConfigDefault wraps sonic.ConfigDefault
	// ConfigDefault 包装了 sonic.ConfigDefault
	ConfigDefault = sonicConfig{sonic.ConfigDefault}
)

type sonicConfig struct {
	sonic.API
}

func (s sonicConfig) NewDecoder(r io.Reader) Decoder {
	return s.API.NewDecoder(r)
}

func (s sonicConfig) NewEncoder(w io.Writer) Encoder {
	return s.API.NewEncoder(w)
}
