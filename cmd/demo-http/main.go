package main

import (
	"encoding/json"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

var frontendPage = template.Must(template.New("frontend").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <title>{{.}}</title>
</head>
<body>
  <h1>{{.}}</h1>
  <p><a href="/backend/health">Check backend health</a></p>
</body>
</html>
`))

func main() {
	mux := http.NewServeMux()

	switch mode := os.Getenv("DEMO_MODE"); mode {
	case "frontend":
		name := os.Getenv("FRONTEND_NAME")
		healthURL := os.Getenv("BACKEND_HEALTH_URL")
		if name == "" || healthURL == "" {
			log.Fatal("frontend requires FRONTEND_NAME and BACKEND_HEALTH_URL")
		}
		registerFrontend(mux, name, healthURL)
	case "backend":
		mux.HandleFunc("GET /health", health)
		mux.HandleFunc("POST /echo", echo)
	default:
		log.Fatalf("DEMO_MODE must be frontend or backend, got %q", mode)
	}

	server := &http.Server{
		Addr:              ":3000",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("demo HTTP server listening on %s", server.Addr)
	log.Fatal(server.ListenAndServe())
}

func registerFrontend(mux *http.ServeMux, name, healthURL string) {
	client := &http.Client{Timeout: 3 * time.Second}

	page := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := frontendPage.Execute(w, name); err != nil {
			log.Printf("write frontend page: %v", err)
		}
	}
	mux.HandleFunc("GET /{$}", page)
	mux.HandleFunc("GET /balanced", page)
	mux.HandleFunc("GET /inspect", inspect)

	mux.HandleFunc("GET /backend/health", func(w http.ResponseWriter, r *http.Request) {
		request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, healthURL, nil)
		if err != nil {
			log.Printf("create backend health request: %v", err)
			http.Error(w, "backend health check failed", http.StatusBadGateway)
			return
		}

		response, err := client.Do(request)
		if err != nil {
			log.Printf("request backend health: %v", err)
			http.Error(w, "backend health check failed", http.StatusBadGateway)
			return
		}
		defer response.Body.Close()

		if response.StatusCode != http.StatusOK {
			http.Error(w, "backend health check failed", http.StatusBadGateway)
			return
		}

		w.Header().Set("Content-Type", response.Header.Get("Content-Type"))
		if _, err := io.Copy(w, response.Body); err != nil {
			log.Printf("write backend health response: %v", err)
		}
	})
}

func inspect(w http.ResponseWriter, r *http.Request) {
	connection := "X-Test"
	if r.Close {
		// Keep the nomination when the HTTP server closes after this response.
		connection += ", close"
	}
	w.Header().Set("Connection", connection)
	w.Header().Set("X-Test", "response")
	w.Header().Set("X-End-To-End", "preserved")
	w.Header().Set("Content-Type", "application/json")

	fields := map[string]string{
		"host":              r.Host,
		"connection":        r.Header.Get("Connection"),
		"x_test":            r.Header.Get("X-Test"),
		"x_forwarded_for":   r.Header.Get("X-Forwarded-For"),
		"x_forwarded_host":  r.Header.Get("X-Forwarded-Host"),
		"x_forwarded_proto": r.Header.Get("X-Forwarded-Proto"),
		"via":               strings.Join(r.Header.Values("Via"), ", "),
	}
	if err := json.NewEncoder(w).Encode(fields); err != nil {
		log.Print("write demo inspection response failed")
	}
}

func health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "ok\n")
}

func echo(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "could not read request body", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	if _, err := w.Write(body); err != nil {
		log.Printf("write echo response: %v", err)
	}
}
