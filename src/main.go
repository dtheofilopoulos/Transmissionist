// Transmissionist: a modern sign-in for Transmission on a Synology NAS, and
// subtitle sorting for Radarr and Sonarr.
//
//	transmissionist serve     the sign-in gateway (started by Package Center)
//	transmissionist subs      the Radarr/Sonarr custom script (Connect → On Import)
//	transmissionist version
package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
)

var version = "dev"

const pkgName = "Transmissionist"

var (
	pkgDir    = envOr("TRANSMISSIONIST_PKGDIR", "/var/packages/"+pkgName)
	varDir    = envOr("TRANSMISSIONIST_VARDIR", filepath.Join(pkgDir, "var"))
	targetDir = envOr("TRANSMISSIONIST_TARGETDIR", filepath.Join(pkgDir, "target"))
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "serve":
		setupLog()
		if err := serve(); err != nil {
			log.Fatal(err)
		}
	case "subs":
		os.Exit(runSubsHook(os.Args[2:]))
	case "version", "--version", "-v":
		fmt.Println(version)
	default:
		fmt.Fprintln(os.Stderr, "usage: transmissionist serve | subs [folder] | version")
		os.Exit(2)
	}
}
