package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"io/fs"
	"log"
	"os"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/migrations"
	_ "github.com/lib/pq"
)

func printManifest() error {
	files, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		return err
	}
	for _, file := range files {
		data, err := fs.ReadFile(migrations.FS, file)
		if err != nil {
			return err
		}
		text := strings.TrimSpace(string(data))
		if text != "" {
			fmt.Printf("%s\t%x\n", file, sha256.Sum256([]byte(text)))
		}
	}
	return nil
}

func runMigrations(dbName string) error {
	dsn := "postgres://fixture@127.0.0.1:5432/" + dbName + "?sslmode=disable&connect_timeout=5&TimeZone=UTC"
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if err := repository.ApplyMigrations(ctx, db); err != nil {
		return err
	}
	var count int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		return err
	}
	fmt.Printf("Applied or verified %d migrations\n", count)
	return nil
}

func main() {
	var err error
	if len(os.Args) != 2 {
		log.Fatal("expected manifest or a disposable database name")
	}
	switch os.Args[1] {
	case "manifest":
		err = printManifest()
	case "fixture_upgrade_classified", "fixture_upgrade_older":
		err = runMigrations(os.Args[1])
	default:
		log.Fatal("expected manifest or a disposable database name")
	}
	if err != nil {
		log.Fatal(err)
	}
}
