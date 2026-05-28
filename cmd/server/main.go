package main

import (
	"log"
	"net/http"
	"os"

	"zkxinshu.com/open-source/ai-site-builder/internal/aisite"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8083"
	}

	store := aisite.NewStore()
	mux := http.NewServeMux()
	aisite.RegisterRoutes(mux, store)

	log.Printf("server listening on http://127.0.0.1:%s", port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}
