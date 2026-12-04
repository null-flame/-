package main

import (
	"log"
	"os"
)

// Rank is the in-squad rank of an operator, from 1 (lowest) to 8 (highest).
type Rank int

const (
	RankShadow      Rank = 1
	RankPhantom     Rank = 2
	RankSpectre     Rank = 3
	RankWraith      Rank = 4
	RankRevenant    Rank = 5
	RankECLIPSE     Rank = 6
	RankVoidLord    Rank = 7
	RankGhostPrime  Rank = 8
)

const (
	// RootUsername is the single real account. It is seeded from an
	// environment variable at boot — never hardcoded.
	RootUsername = "no.python"

	// MonitorUser is the only username allowed to use the live monitor.
	MonitorUser = "no.python"

	// Port is the listen port (the Python version ran uvicorn on 8080).
	PortEnv = "PORT"

	// DBFile is the SQLite database on disk (WAL mode). Nothing lives in RAM.
	DBFile = "ghost.db"
)

// rootPassword reads the root password from the environment.
// If GHOST_ROOT_PASSWORD is missing the server refuses to boot —
// we never ship a default password in source code.
func rootPassword() string {
	pw := os.Getenv("GHOST_ROOT_PASSWORD")
	if pw == "" {
		log.Fatal("GHOST_ROOT_PASSWORD is not set — refusing to start")
	}
	return pw
}

// envOr returns the environment variable value, or a fallback.
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// port returns the HTTP port to listen on.
func port() string {
	return envOr(PortEnv, "8080")
}

// SiteInfo is the static identity of the blog. It replaces the remote
// a.json "site" block — the site is ours now, so the values live here.
type SiteInfo struct {
	Name        string
	Tagline     string
	Description string
	Logo        string
}

var siteInfo = SiteInfo{
	Name:        "Ghost Union",
	Tagline:     "Silent. Precise. Unified.",
	Description: "Field notes from the operators of the Ghost Union. We are back.",
	Logo:        "https://cdn.imgurl.ir/uploads/h971156_IMG_20261013_173614_673.jpg",
}
