package linter

import (
	"reflect"
	"sync"
)

// keptValues has one value of each type, for as long as its driver lives.
type keptValues struct{ values sync.Map }

// Kept returns the value of type T that a driver keeps from one call to the next,
// and creates it for the first rule that asks. Driver.Run keeps only the value of
// its first worker; the others start with new ones. Calls can run at the same time, so
// the value needs a lock of its own, and it must not trust what it saw in an
// earlier call: the files can have changed. In a Pass that no driver made,
// nothing is kept.
func Kept[T any](p *Pass, create func() T) T {
	kept := RunShared(p, func() *keptValues { return new(keptValues) })
	key := reflect.TypeFor[T]()
	if value, ok := kept.values.Load(key); ok {
		return value.(T)
	}
	value, _ := kept.values.LoadOrStore(key, create())
	return value.(T)
}
