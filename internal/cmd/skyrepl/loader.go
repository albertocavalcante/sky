package skyrepl

import (
	"context"
	"fmt"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// loader runs the files that load() names, each once. It belongs to one
// invocation and propagates IO and cancellation.
type loader struct {
	ctx     context.Context
	opts    *syntax.FileOptions
	modules starlark.StringDict // predeclared in every file
	running *interrupts
	cache   map[string]*loaded // nil while the file runs
}

type loaded struct {
	globals starlark.StringDict
	err     error
}

func newLoader(ctx context.Context, opts *syntax.FileOptions, modules starlark.StringDict, running *interrupts) *loader {
	return &loader{ctx: ctx, opts: opts, modules: modules, running: running, cache: make(map[string]*loaded)}
}

// load implements starlark.Thread.Load. A file stopped by an interrupt runs
// again when next loaded.
func (l *loader) load(parent *starlark.Thread, name string) (starlark.StringDict, error) {
	if cached, exists := l.cache[name]; exists {
		if cached == nil {
			return nil, fmt.Errorf("cycle in load graph: %s", name)
		}
		return cached.globals, cached.err
	}
	l.cache[name] = nil
	child := &starlark.Thread{Name: "exec " + name, Load: l.load, Print: parent.Print}
	child.SetLocal("context", l.ctx)
	stop := context.AfterFunc(l.ctx, func() { child.Cancel(l.ctx.Err().Error()) })
	l.running.add(child)
	globals, err := starlark.ExecFileOptions(l.opts, child, name, nil, l.modules)
	interrupted := l.running.remove(child)
	stop()
	if err != nil && interrupted {
		delete(l.cache, name)
		return nil, err
	}
	l.cache[name] = &loaded{globals: globals, err: err}
	return globals, err
}

// forgetFailures lets files that failed to load run again, because the user may
// have fixed them since.
func (l *loader) forgetFailures() {
	for name, file := range l.cache {
		if file != nil && file.err != nil {
			delete(l.cache, name)
		}
	}
}
