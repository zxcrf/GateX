package guard

import (
	"reflect"
	"slices"
	"unsafe"
)

// acOutputKind tells the engine what a match means, so one automaton can carry
// the keyword list, the whitelist and the regex anchor prefixes at once and the
// scan stays a single pass over the text.
type acOutputKind uint8

const (
	acOutKeyword     acOutputKind = 1
	acOutWhitelist   acOutputKind = 2
	acOutRegexAnchor acOutputKind = 3
)

// ACEntry is one pattern compiled into the automaton.
type ACEntry struct {
	Kind    acOutputKind
	RuleIdx uint32
	Pattern string
}

// acNode is one automaton state. It holds no pointers on purpose: the whole
// nodes slice is then noscan, so the GC never walks it even though the snapshot
// is long-lived and shared by every request.
type acNode struct {
	edgeStart uint32
	edgeCount uint16
	_         uint16
	fail      uint32
	outStart  uint32
	outCount  uint32
	dictLink  uint32 // nearest fail ancestor that has outputs; 0 = none
}

// acEdge is one transition. Edges of a node are contiguous and sorted by ch, so
// a lookup is a binary search over a cache-friendly run of 8-byte entries.
type acEdge struct {
	ch   rune
	next uint32
}

// acOutput is one pattern that ends at a state. runeLen is the pattern length in
// normalised runes, which is what turns the scan position into a start index.
type acOutput struct {
	kind    acOutputKind
	ruleIdx uint32
	runeLen uint16
}

// ACAutomaton is the flattened Aho-Corasick automaton. It is immutable once
// built and safe for concurrent scans.
type ACAutomaton struct {
	nodes   []acNode
	edges   []acEdge
	outputs []acOutput
	// rootASCII is a direct lookup for the root state's ASCII transitions. Most
	// text is ASCII, so this removes the binary search from the common path.
	// 0 means "no such edge" — node 0 is the root and is never a child.
	rootASCII [128]uint32
}

// Compile-time guard: acNode must stay exactly 24 bytes. The size is a proxy
// for "pointer-free" — a pointer would push the struct past 24 on a 64-bit
// build — and the runtime check below makes the property explicit.
var _ [unsafe.Sizeof(acNode{}) - 24]struct{}
var _ [24 - unsafe.Sizeof(acNode{})]struct{}

// acNodeHasNoPointers walks the fields once at init: a pointer field would make
// the nodes slice scan during GC, which is the whole point of the flat layout.
var acNodeHasNoPointers = func() bool {
	t := reflect.TypeOf(acNode{})
	for i := 0; i < t.NumField(); i++ {
		if t.Field(i).Type.Kind() == reflect.Pointer {
			return false
		}
	}
	return true
}()

// BuildAC compiles entries into an automaton.
//
// Word-list patterns are folded with Normalize first, so a rule stored as
// "Ｓｅｃｒｅｔ" or with a stray zero-width character still matches the normalised
// text. The fold is idempotent, so a caller that already normalised its patterns
// loses nothing.
//
// Regex anchor prefixes are taken verbatim instead: the anchor automaton scans
// the original text, and a regular expression is case-sensitive by design, so
// lower-casing "SK-" would make the prefilter miss every match the expression
// would have found.
//
// The build uses a temporary map-backed trie and flattens it once at the end:
// the maps are what make construction simple, and dropping them keeps the
// long-lived snapshot compact and pointer-free.
func BuildAC(entries []ACEntry) *ACAutomaton {
	if !acNodeHasNoPointers {
		// Only reachable if someone adds a pointer field to acNode. The flat
		// layout exists so the nodes slice is not scanned by the GC; silently
		// losing that would be worse than refusing to build.
		panic("guard: acNode gained a pointer field; the flat automaton would be scanned by the GC")
	}
	type trieNode struct {
		children map[rune]uint32
		outputs  []acOutput
	}
	trie := make([]trieNode, 1, len(entries)+1)
	trie[0].children = make(map[rune]uint32, 8)

	for _, e := range entries {
		pat := []rune(e.Pattern)
		if e.Kind != acOutRegexAnchor {
			pat = Normalize(e.Pattern).Runes
		}
		if len(pat) == 0 {
			// An empty pattern would match at every position. The store already
			// rejects one, so drop it here rather than poison the automaton.
			continue
		}
		cur := uint32(0)
		for _, r := range pat {
			next, ok := trie[cur].children[r]
			if !ok {
				next = uint32(len(trie))
				trie = append(trie, trieNode{})
				if trie[cur].children == nil {
					trie[cur].children = make(map[rune]uint32, 4)
				}
				trie[cur].children[r] = next
			}
			cur = next
		}
		runeLen := len(pat)
		if runeLen > 0xFFFF {
			runeLen = 0xFFFF
		}
		trie[cur].outputs = append(trie[cur].outputs, acOutput{
			kind:    e.Kind,
			ruleIdx: e.RuleIdx,
			runeLen: uint16(runeLen),
		})
	}

	// BFS computes fail and dictLink, and its visit order doubles as the flatten
	// order: a node is always emitted after its fail target, so Scan can follow
	// fail links without a visited set or a depth check.
	n := len(trie)
	fail := make([]uint32, n)
	dict := make([]uint32, n)
	order := make([]uint32, 0, n)
	order = append(order, 0)
	for i := 0; i < len(order); i++ {
		u := order[i]
		for _, ch := range sortedChildren(trie[u].children) {
			v := trie[u].children[ch]
			order = append(order, v)
			if u != 0 {
				// Walk up the fail chain until some ancestor has a ch edge. The
				// root is the last resort and always terminates the loop.
				for f := fail[u]; ; f = fail[f] {
					if nxt, ok := trie[f].children[ch]; ok {
						fail[v] = nxt
						break
					}
					if f == 0 {
						break
					}
				}
			}
			// dictLink skips the fail ancestors that carry no output, so a scan
			// walks only the states that actually report something. Expanding
			// the output chain here instead would be O(n^2) on nested prefixes.
			if len(trie[fail[v]].outputs) > 0 {
				dict[v] = fail[v]
			} else {
				dict[v] = dict[fail[v]]
			}
		}
	}

	newIdx := make([]uint32, n)
	for i, old := range order {
		newIdx[old] = uint32(i)
	}
	edgeTotal, outTotal := 0, 0
	for _, old := range order {
		edgeTotal += len(trie[old].children)
		outTotal += len(trie[old].outputs)
	}
	a := &ACAutomaton{
		nodes:   make([]acNode, n),
		edges:   make([]acEdge, 0, edgeTotal),
		outputs: make([]acOutput, 0, outTotal),
	}
	for i, old := range order {
		keys := sortedChildren(trie[old].children)
		node := acNode{
			edgeStart: uint32(len(a.edges)),
			// A state with more than 65535 distinct children would need a rule
			// set larger than any real word list, so the uint16 is safe.
			edgeCount: uint16(len(keys)),
			fail:      newIdx[fail[old]],
			outStart:  uint32(len(a.outputs)),
			outCount:  uint32(len(trie[old].outputs)),
			dictLink:  newIdx[dict[old]],
		}
		for _, ch := range keys {
			a.edges = append(a.edges, acEdge{ch: ch, next: newIdx[trie[old].children[ch]]})
		}
		a.outputs = append(a.outputs, trie[old].outputs...)
		a.nodes[i] = node
	}

	root := a.nodes[0]
	for _, e := range a.edges[root.edgeStart : root.edgeStart+uint32(root.edgeCount)] {
		if e.ch < 128 {
			a.rootASCII[e.ch] = e.next
		}
	}
	return a
}

// sortedChildren returns the child runes of a trie node in ascending order. The
// sort makes the flattened edge runs binary-searchable and the node numbering
// deterministic, which keeps a rebuilt snapshot byte-identical.
func sortedChildren(m map[rune]uint32) []rune {
	keys := make([]rune, 0, len(m))
	for ch := range m {
		keys = append(keys, ch)
	}
	slices.Sort(keys)
	return keys
}

// NodeCount is the number of states, reported as RuntimeStatus.ACNodes.
func (a *ACAutomaton) NodeCount() int {
	if a == nil {
		return 0
	}
	return len(a.nodes)
}

// Scan calls fn for every match. start and end are rune indices into runes,
// end exclusive.
//
// The scan allocates nothing and does not recurse: it is on the request path and
// runs once per input text. Overlapping and nested matches are all reported —
// arbitration is the engine's job, not the automaton's.
func (a *ACAutomaton) Scan(runes []rune, fn func(kind acOutputKind, ruleIdx uint32, start, end int)) {
	if a == nil || len(a.nodes) == 0 || fn == nil {
		return
	}
	state := uint32(0)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		// Follow fail links until a transition exists. The root's ASCII table
		// makes the common case a single load.
		for {
			if next := a.step(state, ch); next != 0 {
				state = next
				break
			}
			if state == 0 {
				break
			}
			state = a.nodes[state].fail
		}
		// Report the state's own outputs, then those of its nearest reporting
		// fail ancestors. The chain is short because dictLink skips silent
		// states.
		for s := state; s != 0; s = a.nodes[s].dictLink {
			node := a.nodes[s]
			for k := uint32(0); k < node.outCount; k++ {
				out := a.outputs[node.outStart+k]
				fn(out.kind, out.ruleIdx, i-int(out.runeLen)+1, i+1)
			}
		}
	}
}

// step returns the transition out of state on ch, or 0 when there is none.
func (a *ACAutomaton) step(state uint32, ch rune) uint32 {
	if state == 0 && ch < 128 {
		return a.rootASCII[ch]
	}
	node := &a.nodes[state]
	lo, hi := uint32(0), uint32(node.edgeCount)
	for lo < hi {
		mid := (lo + hi) / 2
		e := a.edges[node.edgeStart+mid]
		switch {
		case e.ch < ch:
			lo = mid + 1
		case e.ch > ch:
			hi = mid
		default:
			return e.next
		}
	}
	return 0
}
