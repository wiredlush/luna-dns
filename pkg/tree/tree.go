package tree

import "unique"

type Tree struct {
	exact     map[string]unique.Handle[string]
	wildcards map[string]unique.Handle[string]
	fallback  string
}

func NewTree() *Tree {
	return &Tree{exact: make(map[string]unique.Handle[string])}
}
