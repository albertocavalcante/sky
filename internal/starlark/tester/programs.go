package tester

import (
	"crypto/sha256"
	"sync"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// Programs holds the compiled files that the runners of one run share, so that a
// library which many test files load is compiled once. Only the code is shared:
// each test file still runs the library itself and gets its own values.
type Programs struct {
	mu    sync.Mutex
	files map[programKey][]*program
}

// programKey is what the code depends on besides the predeclared names.
type programKey struct {
	name   string // in positions
	src    [sha256.Size]byte
	marked bool // with a marker at each statement, for coverage
}

type program struct {
	predeclared map[string]bool

	once      sync.Once
	code      *starlark.Program
	positions []syntax.Position // of the statements, if marked
	err       error
}

// NewPrograms returns an empty set of compiled files.
func NewPrograms() *Programs {
	return &Programs{files: make(map[programKey][]*program)}
}

// compile returns the compiled file, which may be shared. A nil set shares nothing.
func (p *Programs) compile(name string, src []byte, marked bool, predeclared starlark.StringDict) *program {
	prog := p.find(programKey{name, sha256.Sum256(src), marked}, predeclared)
	prog.once.Do(func() {
		// The language options are those of starlark.ExecFile.
		options := starlark.CompileOptions{StatementCoverage: marked}
		_, prog.code, prog.err = starlark.SourceProgramWithCompileOptions(
			syntax.LegacyFileOptions(),
			options,
			name,
			src,
			predeclared.Has,
		)
		if prog.err == nil && marked {
			prog.positions = prog.code.StatementPositions()
		}
	})
	return prog
}

// find returns the entry for a file, which the first caller compiles.
func (p *Programs) find(key programKey, predeclared starlark.StringDict) *program {
	if p == nil {
		return &program{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, prog := range p.files[key] {
		if sameNames(prog.predeclared, predeclared) {
			return prog
		}
	}
	prog := &program{predeclared: make(map[string]bool, len(predeclared))}
	for name := range predeclared {
		prog.predeclared[name] = true
	}
	p.files[key] = append(p.files[key], prog)
	return prog
}

func sameNames(names map[string]bool, values starlark.StringDict) bool {
	if len(names) != len(values) {
		return false
	}
	for name := range values {
		if !names[name] {
			return false
		}
	}
	return true
}
