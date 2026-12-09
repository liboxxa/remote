package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/liboxxa/romate/server/signaling"
)

func main() {
	address := flag.String("listen", "127.0.0.1:8443", "HTTPS address")
	cert := flag.String("cert", "", "PEM TLS certificate")
	key := flag.String("key", "", "PEM TLS private key")
	flag.Parse()
	if err := run(*address, *cert, *key); err != nil {
		log.Fatal(err)
	}
}

func run(address, cert, key string) error {
	if cert == "" || key == "" {
		return errors.New("-cert and -key are required")
	}
	ice, err := signaling.NewICE(os.Getenv("ROMATE_STUN_URLS"), os.Getenv("ROMATE_TURN_URLS"), os.Getenv("ROMATE_TURN_SECRET"))
	if err != nil {
		return err
	}
	handler, err := signaling.New(os.Getenv("ROMATE_ENROLLMENT_TOKEN"), ice)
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
	log.Printf("Romate signaling (HTTPS) on %s", address)
	err = server.ListenAndServeTLS(cert, key)
	stop()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
