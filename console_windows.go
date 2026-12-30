package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// turnOnEscapeCodes makes the console of a file do what escape codes say. A Windows
// console prints them as text until a program asks for this, and an old one always
// does, which is an error here. restore puts the console back, because its settings
// stay when the program ends.
func turnOnEscapeCodes(file *os.File) (restore func(), err error) {
	console := windows.Handle(file.Fd())
	var before uint32
	if err := windows.GetConsoleMode(console, &before); err != nil {
		return nil, err
	}
	const codes = windows.ENABLE_PROCESSED_OUTPUT | windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING
	if before&codes == codes {
		return func() {}, nil
	}
	if err := windows.SetConsoleMode(console, before|codes); err != nil {
		return nil, err
	}
	return func() { _ = windows.SetConsoleMode(console, before) }, nil
}
