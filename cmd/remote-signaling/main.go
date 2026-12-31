package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"remote/internal/configenv"
	"remote/server/signaling"
)

func main() {
	address := flag.String("listen", "127.0.0.1:8443", "HTTPS address")
	cert := flag.String("cert", "", "PEM TLS certificate")
	key := flag.String("key", "", "PEM TLS private key")
	accounts := flag.String("accounts-db", "", "local database path for optional operator accounts and registered hosts")
	flag.Parse()
	if err := run(*address, *cert, *key, *accounts); err != nil {
		log.Fatal(err)
	}
}

func run(address, cert, key, accounts string) error {
	if cert == "" || key == "" {
		return errors.New("-cert and -key are required")
	}
	turnSecret, err := readSecret("REMOTE_TURN_SECRET")
	if err != nil {
		return err
	}
	enrollment, err := readSecret("REMOTE_ENROLLMENT_TOKEN")
	if err != nil {
		return err
	}
	signup, err := readSecret("REMOTE_SIGNUP_TOKEN")
	if err != nil {
		return err
	}
	ice, err := signaling.NewICE(configenv.Get("REMOTE_STUN_URLS"), configenv.Get("REMOTE_TURN_URLS"), turnSecret)
	if err != nil {
		return err
	}
	var directory *signaling.Directory
	if accounts != "" {
		directory, err = signaling.OpenDirectory(accounts, signup)
		if err != nil {
			return err
		}
		defer directory.Close()
		if configenv.Get("REMOTE_AUTO_REGISTER") == "1" {
			directory.EnableAutomaticDevices()
		}
	} else if signup != "" {
		return errors.New("REMOTE_SIGNUP_TOKEN requires -accounts-db")
	}
	handler, err := signaling.New(enrollment, ice, directory)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{
		Addr: address, Handler: handler, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second,
		WriteTimeout: 18 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 8 * 1024,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				handler.Sweep()
			case <-ctx.Done():
				grace, cancel := context.WithTimeout(context.Background(), 12*time.Second)
				defer cancel()
				if err := server.Shutdown(grace); err != nil {
					_ = server.Close()
				}
				return
			}
		}
	}()
	log.Printf("Remote signaling (HTTPS) on %s", address)
	err = server.ListenAndServeTLS(cert, key)
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func readSecret(name string) (string, error) {
	name = configenv.Name(name)
	value, filePath := os.Getenv(name), os.Getenv(name+"_FILE")
	if filePath == "" {
		return value, nil
	}
	if value != "" {
		return "", fmt.Errorf("set only one of %s and %s_FILE", name, name)
	}
	file, err := os.Open(filePath)
	if err != nil {
		return "", fmt.Errorf("open %s_FILE: %w", name, err)
	}
	defer file.Close()
	const maxSecretFile = 128
	raw, err := io.ReadAll(io.LimitReader(file, maxSecretFile+1))
	if err != nil {
		return "", fmt.Errorf("read %s_FILE: %w", name, err)
	}
	if len(raw) > maxSecretFile {
		return "", fmt.Errorf("%s_FILE exceeds %d bytes", name, maxSecretFile)
	}
	return strings.TrimSpace(string(raw)), nil
}
