//go:build !embed_frontend

package main

import "os"

var frontendFiles = os.DirFS("web/dist")
