// Command update-manifest creates the key pair Theseus releases are signed with,
// and writes the signed update manifest (theseus-update.json) of a release.
//
//	go run ./scripts/update-manifest genkey -private <file>
//	    Creates a key pair: the private key (base64 seed) goes to <file>
//	    (mode 0600, refused if it exists) and the public key to
//	    internal/update/update_key.pub. Keep the private key out of Git;
//	    the release workflow reads it from the THESEUS_UPDATE_SIGNING_KEY secret.
//
//	THESEUS_UPDATE_SIGNING_KEY=<base64 seed> go run ./scripts/update-manifest manifest \
//	    -version 1.2.0 -dir <release assets> -url <download URL base> [-notes <file>] [-out <file>]
//	    Signs the update archives and the files Theseus installs next to its
//	    executable on Linux and Windows, and writes the manifest. Every
//	    expected asset must be in -dir.
//
//	THESEUS_UPDATE_SIGNING_KEY=<base64 seed> go run ./scripts/update-manifest plugins \
//	    -version 1.2.0 -dir <plugin archives> -url <download URL base> [-out <file>]
//	    Lists the plugin archives of the release and writes the list and, next to
//	    it, its signature (.sig).
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fqix/theseus/internal/plugin"
	"github.com/fqix/theseus/internal/update"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: update-manifest genkey|manifest|plugins [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "genkey":
		err = genkey(os.Args[2:])
	case "manifest":
		err = manifest(os.Args[2:])
	case "plugins":
		err = plugins(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "update-manifest:", err)
		os.Exit(1)
	}
}

func genkey(args []string) error {
	fs := flag.NewFlagSet("genkey", flag.ExitOnError)
	priv := fs.String("private", "", "file to write the private key to (must not exist)")
	pub := fs.String("public", "internal/update/update_key.pub", "file to write the public key to")
	_ = fs.Parse(args)
	if *priv == "" {
		return errors.New("-private is required")
	}
	pk, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*priv, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(sk.Seed())); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	content := "# Public key Theseus releases are signed with (base64 of the raw ed25519 key).\n" +
		"# Created by: go run ./scripts/update-manifest genkey\n" +
		base64.StdEncoding.EncodeToString(pk) + "\n"
	if err := os.WriteFile(*pub, []byte(content), 0o644); err != nil {
		return err
	}
	fmt.Printf("private key: %s (store it as the THESEUS_UPDATE_SIGNING_KEY secret, then delete or lock it away)\npublic key:  %s\n", *priv, *pub)
	return nil
}

func manifest(args []string) error {
	fs := flag.NewFlagSet("manifest", flag.ExitOnError)
	version := fs.String("version", "", "release version, without the leading v")
	dir := fs.String("dir", "", "directory holding the release assets")
	base := fs.String("url", "", "URL the assets are downloaded from, e.g. https://github.com/fqix/theseus/releases/download/v1.2.0")
	notes := fs.String("notes", "", "optional file with release notes (Markdown)")
	out := fs.String("out", update.ManifestName, "manifest file to write")
	_ = fs.Parse(args)
	v := strings.TrimPrefix(*version, "v")
	if v == "" || *dir == "" || *base == "" {
		return errors.New("-version, -dir and -url are required")
	}
	key, err := update.ParsePrivateKey(os.Getenv("THESEUS_UPDATE_SIGNING_KEY"))
	if err != nil {
		return fmt.Errorf("THESEUS_UPDATE_SIGNING_KEY: %w", err)
	}
	var notesText string
	if *notes != "" {
		b, err := os.ReadFile(*notes)
		if err != nil {
			return err
		}
		notesText = string(b)
	}
	m, err := update.BuildManifest(key, v, *dir, *base, notesText, time.Now())
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s: %d artifacts, %d files\n", *out, len(m.Artifacts), len(m.Metadata.Files))
	return nil
}

func plugins(args []string) error {
	fs := flag.NewFlagSet("plugins", flag.ExitOnError)
	version := fs.String("version", "", "release version, without the leading v")
	dir := fs.String("dir", "", "directory holding the plugin archives")
	base := fs.String("url", "", "URL the archives are downloaded from, as for manifest")
	out := fs.String("out", plugin.IndexName, "file to write the list to")
	_ = fs.Parse(args)
	v := strings.TrimPrefix(*version, "v")
	if v == "" || *dir == "" || *base == "" {
		return errors.New("-version, -dir and -url are required")
	}
	key, err := update.ParsePrivateKey(os.Getenv("THESEUS_UPDATE_SIGNING_KEY"))
	if err != nil {
		return fmt.Errorf("THESEUS_UPDATE_SIGNING_KEY: %w", err)
	}
	index, sig, err := plugin.BuildIndex(key, v, *dir, *base)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, index, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(*out+plugin.IndexSignatureSuffix, sig, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s and its signature\n", *out)
	return nil
}
