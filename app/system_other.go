//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// Enough to run and test the app away from Windows.

func appHome() string         { return filepath.Join(os.Getenv("HOME"), ".backseat") }
func documentsFolder() string { return filepath.Join(os.Getenv("HOME"), "Documents") }
func steamFolders() []string  { return []string{filepath.Join(os.Getenv("HOME"), ".steam", "steam")} }
func gameIsOpen(string) bool  { return false }
func openBrowser(string)      {}
func showFile(string)         {}
func complain(text string)    { fmt.Fprintln(os.Stderr, text) }
