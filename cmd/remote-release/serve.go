package main

import (
	"crypto/tls"
	"errors"
	"flag"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const releasePath = "/releases/"
const manifestLimit = 28 << 10

var packageName = regexp.MustCompile(`^(Remote|Romate)-[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,5}-(x64\.msi|Android\.apk)$`)

// Installed clients construct the URL locally and refuse redirects. Both
// spellings must resolve to the same immutable bytes, including older releases.
func openRelease(root *os.Root, name string) (*os.File, error) {
	if name == "latest.rmu" {
		return root.Open(name)
	}
	_, suffix, _ := strings.Cut(name, "-")
	file, err := root.Open("Remote-" + suffix)
	if errors.Is(err, os.ErrNotExist) {
		return root.Open("Romate-" + suffix)
	}
	return file, err
}

func serveCommand(flags *flag.FlagSet, arguments []string) error {
	addr := flags.String("listen", "127.0.0.1:8444", "HTTPS bind address")
	dir := flags.String("dir", "", "dedicated directory containing only public release artifacts")
	cert := flags.String("cert", "", "PEM TLS certificate")
	key := flags.String("tls-key", "", "PEM TLS private key")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if flags.NArg() != 0 || *dir == "" || *cert == "" || *key == "" {
		return errors.New("serve requires -dir, -cert and -tls-key")
	}
	root, err := os.OpenRoot(*dir)
	if err != nil {
		return err
	}
	defer root.Close()

	handler := releaseHandler(root)
	server := &http.Server{
		Addr: *addr, Handler: handler, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 8 * time.Second,
		IdleTimeout: 20 * time.Second, WriteTimeout: 5 * time.Minute, MaxHeaderBytes: 8 * 1024,
	}
	return server.ListenAndServeTLS(*cert, *key)
}

func releaseHandler(root *os.Root) http.HandlerFunc {
	downloads := make(chan struct{}, 8)
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, releasePath) || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, releasePath)
		manifest := name == "latest.rmu"
		if !manifest && !packageName.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		file, err := openRelease(root, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer file.Close()
		info, err := file.Stat()
		limit := int64(maxPackageSize)
		if manifest {
			limit = manifestLimit
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > limit {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Range") != "" {
			// 客户端一次读取有界的完整文件，不接受重叠范围请求。
			w.Header().Set("Accept-Ranges", "none")
			http.Error(w, "Partial download unsupported", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if !manifest && r.Method == http.MethodGet {
			select {
			case downloads <- struct{}{}:
				defer func() { <-downloads }()
			default:
				w.Header().Set("Retry-After", "30")
				http.Error(w, "Download service busy", http.StatusServiceUnavailable)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "application/octet-stream")
		if manifest {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		}
		http.ServeContent(w, r, name, info.ModTime(), file)
	}
}
