//go:build nosqlite

package store

import (
	"strings"

	"nekomata/internal/domain"
)

func newID() string                    { return string(domain.NewID()) }
func lower(s string) string            { return strings.ToLower(s) }
func contains(hay, needle string) bool { return strings.Contains(hay, needle) }
