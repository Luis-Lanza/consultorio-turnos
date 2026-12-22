package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	path := flag.String("db", "data/consultorio.db", "SQLite database file")
	backupDir := flag.String("backup-dir", "data/backups", "Private managed SQLite backup directory (never serve publicly)")
	restoreID := flag.String("restore-backup", "", "Offline restore of a managed backup ID; stop server first; requires -confirm-restore")
	confirmRestore := flag.Bool("confirm-restore", false, "Explicitly consent to replacing database from -restore-backup (restores password and print secret; revokes sessions)")
	printerAddress := flag.String("printer-address", "", "ESC/POS TCP destination (empty disables printing; e.g. 127.0.0.1:9100)")
	setPassword := flag.Bool("set-staff-password", false, "Set personal password from stdin twice (12–128 bytes), revoke sessions and exit; input echoes")
	staffOrigins := flag.String("staff-origins", "http://localhost:5173,http://127.0.0.1:5173,http://luis-ai:5173", "Comma-separated exact browser origins allowed for staff mutations (no wildcard)")
	secureCookie := flag.Bool("staff-secure-cookie", false, "Set Secure session cookie; enable only when browser uses HTTPS")
	flag.Parse()
	if (*restoreID != "") != *confirmRestore || (*restoreID != "" && *setPassword) {
		return errors.New("restore requires -restore-backup ID -confirm-restore and cannot be combined with -set-staff-password")
	}
	canonical, unlock, err := acquireDatabase(*path)
	if err != nil {
		return err
	}
	defer unlock()
	*path = canonical
	if _, err := os.Lstat(*path + ".restore-pending"); err == nil || !os.IsNotExist(err) {
		return errors.New("unfinished restore detected; inspect the private retained original and restore-pending marker locally before starting")
	}
	if *restoreID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := restoreBackup(ctx, *path, *backupDir, *restoreID); err != nil {
			return err
		}
		log.Print("Restore complete. Sessions revoked. Password and print secret came from the backup; use -set-staff-password locally if needed. No receipts were replayed.")
		return nil
	}
	db, err := sql.Open("sqlite", *path)
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err = db.PingContext(ctx)
	cancel()
	if err != nil {
		return err
	}
	if err := initTurns(db); err != nil {
		return err
	}
	security, err := newSecurity(db, strings.Split(*staffOrigins, ","), *secureCookie)
	if err != nil {
		return err
	}
	if *setPassword {
		return configureStaffPassword(security, os.Stdin, os.Stderr)
	}
	printer, err := newPrinter(db, *printerAddress)
	if err != nil {
		return err
	}
	backups, err := newBackupStore(db, *backupDir)
	if err != nil {
		return err
	}
	defer backups.close()
	backupContext, stopBackups := context.WithCancel(context.Background())
	backupDone := make(chan struct{})
	go func() { defer close(backupDone); backups.schedule(backupContext) }()
	defer func() { stopBackups(); <-backupDone }()
	mux := secureMux(db, printer, security, backups)
	server := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	stop, release := signal.NotifyContext(context.Background(), os.Interrupt)
	defer release()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop.Done():
		case <-done:
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			_ = server.Close()
		}
	}()
	log.Printf("Listening on http://%s", *addr)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
