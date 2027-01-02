package skyrepl

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/albertocavalcante/sky/internal/starlark/filekind"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// loader runs the files that load() names, each once until it changes. It belongs
// to one invocation and propagates IO and cancellation.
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
	source  []byte   // nil if it is not a regular file, such as a pipe
	loads   []string // the files that it loads
}

func newLoader(ctx context.Context, opts *syntax.FileOptions, modules starlark.StringDict, running *interrupts) *loader {
	return &loader{
		ctx:     ctx,
		opts:    opts,
		modules: modules,
		running: running,
		cache:   make(map[string]*loaded),
	}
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

	file := &loaded{}
	var src any // nil lets the interpreter read the file and report errors
	if content, err := filekind.ReadRegularFile(name); err == nil {
		file.source, src = content, content
	}
	load := func(thread *starlark.Thread, dep string) (starlark.StringDict, error) {
		file.loads = append(file.loads, dep)
		return l.load(thread, dep)
	}
	child := &starlark.Thread{
		Name:  "exec " + name,
		Load:  load,
		Print: parent.Print,
	}
	child.SetLocal("context", l.ctx)

	stop := context.AfterFunc(l.ctx, func() { child.Cancel(l.ctx.Err().Error()) })
	l.running.add(child)
	file.globals, file.err = starlark.ExecFileOptions(l.opts, child, name, src, l.modules)
	interrupted := l.running.remove(child)
	stop()

	if file.err != nil && interrupted {
		delete(l.cache, name)
		return nil, file.err
	}
	l.cache[name] = file
	return file.globals, file.err
}

// refresh lets files run again that failed or changed on disk, and the files that
// load them, because the user may have edited them since. Values from before stay
// as they are until the user loads them again. A pipe that loaded is never read
// again, because that could block.
func (l *loader) refresh() {
	for name, file := range l.cache {
		if file.err != nil || file.changed(name) {
			delete(l.cache, name)
		}
	}
	for again := true; again; {
		again = false
		for name, file := range l.cache {
			if file.source != nil && slices.ContainsFunc(file.loads, func(dep string) bool { return l.cache[dep] == nil }) {
				delete(l.cache, name)
				again = true
			}
		}
	}
}

func (f *loaded) changed(name string) bool {
	if f.source == nil {
		return false
	}
	now, err := filekind.ReadRegularFile(name)
	return err != nil || !bytes.Equal(now, f.source)
}
