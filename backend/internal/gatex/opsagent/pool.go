package opsagent

import (
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/SummerTea/agentkit"
)

// maxPooledModels bounds the lazy model-agent pool (#211).
const maxPooledModels = 32

type poolEntry struct {
	agent    *agentkit.Agent
	handler  http.Handler
	lastUsed time.Time
}

// agentPool lazily builds and reuses one AgentKit instance per
// (modelCode, contextWindow). Every instance shares the Service's stores and
// gateway router, so switching models keeps the conversation and its HITL
// checkpoints intact.
type agentPool struct {
	mu      sync.Mutex
	max     int
	now     func() time.Time
	build   func(model string, contextWindow int) (*agentkit.Agent, error)
	entries map[string]*poolEntry
}

func newAgentPool(max int, now func() time.Time, build func(string, int) (*agentkit.Agent, error)) *agentPool {
	if max <= 0 {
		max = maxPooledModels
	}
	if now == nil {
		now = time.Now
	}
	return &agentPool{max: max, now: now, build: build, entries: make(map[string]*poolEntry)}
}

func poolKey(model string, contextWindow int) string {
	return fmt.Sprintf("%s|%d", model, contextWindow)
}

func (p *agentPool) get(model string, contextWindow int) (*poolEntry, error) {
	key := poolKey(model, contextWindow)
	p.mu.Lock()
	defer p.mu.Unlock()

	if entry, ok := p.entries[key]; ok {
		entry.lastUsed = p.now()
		return entry, nil
	}
	if len(p.entries) >= p.max {
		p.evictLocked()
	}
	// The build runs under the lock so two concurrent first requests for the same
	// model never construct (or double-close) an instance.
	ag, err := p.build(model, contextWindow)
	if err != nil {
		return nil, err
	}
	entry := &poolEntry{agent: ag, handler: ag.Handler(), lastUsed: p.now()}
	p.entries[key] = entry
	return entry, nil
}

func (p *agentPool) evictLocked() {
	var oldestKey string
	var oldest time.Time
	for key, entry := range p.entries {
		if oldestKey == "" || entry.lastUsed.Before(oldest) {
			oldestKey, oldest = key, entry.lastUsed
		}
	}
	if oldestKey == "" {
		return
	}
	entry := p.entries[oldestKey]
	delete(p.entries, oldestKey)
	if entry != nil && entry.agent != nil {
		_ = entry.agent.Close()
	}
}

func (p *agentPool) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, entry := range p.entries {
		delete(p.entries, key)
		if entry != nil && entry.agent != nil {
			_ = entry.agent.Close()
		}
	}
}
