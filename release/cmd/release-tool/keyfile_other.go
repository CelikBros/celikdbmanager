//go:build !unix && !windows

package main

import "errors"

// On a system where the tool cannot tell who may read a file, it neither
// makes nor reads a signing key.
func checkKeyFile(string) error {
	return errors.New("this system cannot tell who may read the file; sign on Linux, macOS or Windows")
}

func createPrivate(string, []byte) error {
	return errors.New("this system cannot make a file only its owner may read")
}

func createPrivateDir(string) error {
	return errors.New("this system cannot make a folder only its owner may enter")
}

func checkPrivateDir(string) error {
	return errors.New("this system cannot tell who may enter the folder")
}
