//go:build !darwin

package main

var system = procfs("/proc")
