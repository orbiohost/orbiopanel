//go:build !linux

package commands

import (
	"context"
	"errors"

	"github.com/orbiopanel/orbiopanel/apps/agent/internal/execsafe"
)

// Accounts need Linux; elsewhere every host operation refuses.
type otherHost struct{}

func newHost() hostOps { return otherHost{} }

var errUnsupported = errors.New("hosting accounts need Linux")

func (otherHost) isRoot() bool { return false }
func (otherHost) run(context.Context, execsafe.Binary, []string) error {
	return errUnsupported
}
func (otherHost) ensureHome(string, string, uint32, uint32) error { return errUnsupported }
func (otherHost) removeHome(string, string) (bool, error)         { return false, errUnsupported }
func (otherHost) listHomes(string) ([]string, error)              { return nil, errUnsupported }
func (otherHost) writeRuntime(string, string, uint32, map[string][]byte) error {
	return errUnsupported
}
func (otherHost) removeRuntime(string, string) (bool, error) { return false, errUnsupported }
func (otherHost) ensureDocRoots(string, string, uint32, uint32, []string) error {
	return errUnsupported
}
func (otherHost) writeEdge(string, uint32, map[string][]byte, bool) (bool, error) {
	return false, errUnsupported
}
