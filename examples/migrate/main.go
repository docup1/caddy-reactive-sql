package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		log.Fatalf("create PostgreSQL pool: %v", err)
	}
	defer pool.Close()
	if err = pool.Ping(ctx); err != nil {
		log.Fatalf("connect to PostgreSQL: %v", err)
	}
	files, err := filepath.Glob("examples/migrations/*.sql")
	if err != nil {
		log.Fatalf("find migrations: %v", err)
	}
	if len(files) == 0 {
		log.Fatal("no SQL migrations found")
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		log.Fatalf("acquire migration connection: %v", err)
	}
	defer conn.Release()
	for _, path := range files {
		contents, readErr := os.ReadFile(path)
		if readErr != nil {
			log.Fatalf("read migration %s: %v", path, readErr)
		}
		if _, err = conn.Exec(ctx, string(contents)); err != nil {
			log.Fatalf("apply migration %s: %v", path, err)
		}
		log.Printf("applied %s", path)
	}
}
