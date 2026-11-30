package wire

// syncbuf.go —— 并发安全的 stderr 收集器（serve 形态与 uiproxy 共用）。
// 与已删除的常连 stdio 形态无关：serve 是「stdout 写一帧就绪后就闭嘴」的 HTTP 服务，
// 它的 stderr 仍需要收集起来做诊断。

import (
	"bytes"
	"sync"
)

// syncBuffer 是并发安全的 stderr 收集器（最多留 1MB，避免插件刷日志吃内存）。
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.b.Len() < 1<<20 {
		s.b.Write(p)
	}
	return len(p), nil
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}
