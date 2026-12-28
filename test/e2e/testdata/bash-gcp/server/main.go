// The server of the example: it answers with the environment, the greeting
// variable, whether its secret is set, and a row that it reads from the
// database as the app user.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

type status struct {
	Environment string `json:"environment"`
	Greeting    string `json:"greeting"`
	Secret      bool   `json:"secret"`
	Database    string `json:"database"`
	Error       string `json:"error,omitempty"`
}

func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		result := status{
			Environment: os.Getenv("APP_ENV"),
			Greeting:    os.Getenv("GREETING"),
			Secret:      os.Getenv("SESSION_SECRET") != "",
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		if text, err := greeting(ctx); err != nil {
			result.Error = err.Error()
		} else {
			result.Database = text
		}

		// Cloud Logging reads a line of JSON as a structured entry, with
		// its severity and message.
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{
			"severity": "INFO", "message": "answered " + r.URL.Path,
		})

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	log.Print("listening on port " + port)
	log.Fatal(http.ListenAndServe(":"+port, nil))
}

func greeting(ctx context.Context) (string, error) {
	config, err := pgx.ParseConfig("")
	if err != nil {
		return "", err
	}

	// Cloud Run mounts the Cloud SQL instance as a Unix socket directory.
	config.Host = os.Getenv("DATABASE_SOCKET")
	config.Database = os.Getenv("DATABASE_NAME")
	config.User = os.Getenv("DATABASE_USER")
	config.Password = os.Getenv("DATABASE_PASSWORD")

	connection, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return "", err
	}
	defer connection.Close(ctx)

	var text string

	err = connection.QueryRow(ctx, "SELECT text FROM greeting WHERE id = 1").Scan(&text)

	return text, err
}
