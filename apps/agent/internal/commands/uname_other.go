//go:build !linux

package commands

import "errors"

func uname() (unameInfo, error) { return unameInfo{}, errors.New("agent supports linux only") }
