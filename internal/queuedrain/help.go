package queuedrain

import _ "embed"

//go:embed help.txt
var helpText string

func Help() string {
	return helpText
}
