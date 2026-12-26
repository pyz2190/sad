//go:build !windows && !unix

package store

func ownedByCaller(string) bool { return false }
