// theseus-mcp is the MCP server for Theseus: it serves Kubernetes tools, read-only by default, over
// stdio, using the connections and permissions configured in Theseus.
//
// Environment:
//
//	THESEUS_DATA_DIR  Theseus data directory (default: os.UserConfigDir()/theseus)
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/theseus/internal/mcpserver"
	"github.com/fqix/theseus/internal/model"
	"github.com/fqix/theseus/internal/secret"
	"github.com/fqix/theseus/internal/store"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(version)
		return
	}
	logger := log.New(os.Stderr, "theseus-mcp: ", log.LstdFlags)
	if err := run(logger); err != nil {
		logger.Fatal(err)
	}
}

func run(logger *log.Logger) error {
	dir, err := store.DefaultDir()
	if err != nil {
		return err
	}
	srv := mcpserver.New(mcpserver.Options{
		Config:  store.New(dir, nil),
		Secrets: &lazySecrets{dir: dir},
		Logger:  logger,
	})
	defer srv.Close()
	ms, err := srv.MCPServer(version)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go srv.FollowTools(ctx, ms, 3*time.Second)
	logger.Printf("serving on stdio (version %s, data dir %s)", version, dir)
	if err := ms.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// lazySecrets opens the master key on first use, so theseus-mcp touches the
// system keyring only when a connection needs theseus-held credentials.
// A failure is not cached: once the user unlocks the keyring, the next call works.
type lazySecrets struct {
	dir string
	mu  sync.Mutex
	st  *store.Store
}

func (l *lazySecrets) GetSecret(ref model.SecretRef) ([]byte, error) {
	l.mu.Lock()
	if l.st == nil {
		key, err := secret.LoadMasterKey(secret.SystemKeyStore())
		if errors.Is(err, secret.ErrNotFound) {
			err = fmt.Errorf("%w: no master key yet; open Theseus once to create it", secret.ErrKeyringAccess)
		}
		if err != nil {
			l.mu.Unlock()
			return nil, err
		}
		c, err := secret.NewCipher(key)
		if err != nil {
			l.mu.Unlock()
			return nil, err
		}
		l.st = store.New(l.dir, c)
	}
	st := l.st
	l.mu.Unlock()
	return st.GetSecret(ref)
}
