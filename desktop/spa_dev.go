//go:build !production

package main

import "os"

func devServerURL() string {
	return os.Getenv("FRONTEND_DEVSERVER_URL")
}
