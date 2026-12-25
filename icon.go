package main

import _ "embed"

// appIcon is KaliumTerm's logo, a 1024x1024 PNG. mygo build also reads it from
// resources/icon.png for the executable and bundle icons.
//
//go:embed resources/icon.png
var appIcon []byte
