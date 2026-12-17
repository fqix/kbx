// kbx-mcp is the MCP server for kbx: it serves read-only Kubernetes tools over
// stdio, using the connections and permissions configured in kbx.
//
// Environment:
//
//	KBX_DATA_DIR       kbx data directory (default: os.UserConfigDir()/kbx)
//	KBX_AGENT_DIR      directory of kbx-agent packages for remote modes (default: ~/.kbx/agent)
//	KBX_AGENT_VERSION  agent version to deploy (default: the kbx-mcp version)
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fqix/kbx/internal/mcpserver"
	"github.com/fqix/kbx/internal/model"
	"github.com/fqix/kbx/internal/remote"
	"github.com/fqix/kbx/internal/secret"
	"github.com/fqix/kbx/internal/store"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(version)
		return
	}
	logger := log.New(os.Stderr, "kbx-mcp: ", log.LstdFlags)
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
		Dist:    loadDist(logger),
		Logger:  logger,
	})
	defer srv.Close()
	ms, err := srv.MCPServer(version)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Printf("serving on stdio (version %s, data dir %s)", version, dir)
	if err := ms.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// loadDist finds the agent packages for remote modes; without them only
// direct connections work.
func loadDist(logger *log.Logger) *remote.Dist {
	dir := os.Getenv("KBX_AGENT_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			logger.Printf("remote modes unavailable: %v", err)
			return nil
		}
		dir = filepath.Join(home, ".kbx", "agent")
	}
	ver := os.Getenv("KBX_AGENT_VERSION")
	if ver == "" {
		ver = version
	}
	d, err := remote.LoadDist(ver, remote.ReleaseURLBase(ver), dir)
	if err != nil {
		logger.Printf("remote modes unavailable: %v", err)
		return nil
	}
	return d
}

// lazySecrets opens the master key on first use, so kbx-mcp touches the
// system keyring only when a connection needs kbx-held credentials.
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
			err = fmt.Errorf("%w: no master key yet; open kbx once to create it", secret.ErrKeyringAccess)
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
