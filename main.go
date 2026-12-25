package main

import (
	_ "embed"

	"kaliumterm/native"
)

// appVersion is set by the release build to the published tag.
var appVersion = "dev"

//go:embed LICENSE
var licenseText string

func main() {
	native.Run(appVersion, appIcon, licenseText)
}
