//go:build !android

package main

const (
	defaultSocket = "/run/laz/laz.sock"
	defaultDir    = "/var/lib/laz"
	defaultBin    = "/usr/lib/laz"
)
