package main

import (
	"log"

	"mika/internal/host"
)

func main() {
	cfg := host.Load(host.FindRoot())
	server, err := host.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	if err := server.Run(); err != nil {
		log.Fatal(err)
	}
}
