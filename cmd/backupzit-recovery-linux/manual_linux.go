//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/max-zit/backupzit/internal/recovery"
)

// asker asks the administrator for what the program needs: lines on in,
// secrets hidden (secret). A value in the environment variable a question
// names is taken without asking: the recovery sheet lists the variables
// (BACKUPZIT_PASSWORD, BACKUPZIT_SFTP_PASSWORD, ...), as the agent reads
// them.
type asker struct {
	in     *bufio.Reader
	out    io.Writer
	getenv func(string) string
	// secret reads a line without showing it; env names the variable that
	// could have given it, for the message when there is no terminal.
	secret func(out io.Writer, question, env string) (string, error)
}

func newAsker() asker {
	return asker{in: bufio.NewReader(os.Stdin), out: os.Stdout, getenv: os.Getenv, secret: readSecret}
}

// line asks for a line, unless env holds it.
func (a asker) line(question, env string) (string, error) {
	if env != "" {
		if v := a.getenv(env); v != "" {
			return v, nil
		}
	}
	fmt.Fprint(a.out, question)
	return readLine(a.in)
}

// hidden asks for a secret, unless env holds it.
func (a asker) hidden(question, env string) (string, error) {
	if v := a.getenv(env); v != "" {
		return v, nil
	}
	return a.secret(a.out, question, env)
}

// readSecret reads a secret from the terminal without echo.
func readSecret(out io.Writer, question, env string) (string, error) {
	fd := int(os.Stdin.Fd()) // #nosec G115 -- file descriptor
	if !term.IsTerminal(fd) {
		return "", errors.New(tf("%s setzen oder im Terminal starten", "set %s or run in a terminal", env))
	}
	fmt.Fprint(out, question)
	p, err := term.ReadPassword(fd)
	fmt.Fprintln(out)
	if err != nil {
		return "", err
	}
	return string(p), nil
}

// chooseLocation offers the repositories found on the mounted disks and
// asks for one of them or another location, for a restore with the
// recovery sheet. "" means the administrator stopped (Enter alone).
func (a asker) chooseLocation(repos []string) (string, error) {
	q := t("Ort des Repositorys (Ordner, smb://, sftp://, s3://, azure://, hardened://), Enter zum Beenden: ",
		"Repository location (folder, smb://, sftp://, s3://, azure://, hardened://), Enter to stop: ")
	if len(repos) > 0 {
		fmt.Fprintln(a.out, t("Repositorys auf den eingehängten Datenträgern:", "Repositories on the mounted disks:"))
		for i, r := range repos {
			fmt.Fprintf(a.out, "  %d) %s\n", i+1, r)
		}
		q = tf("Repository [1-%d] oder Ort (Ordner, smb://, sftp://, s3://, azure://, hardened://), Enter zum Beenden: ",
			"Repository [1-%d] or location (folder, smb://, sftp://, s3://, azure://, hardened://), Enter to stop: ", len(repos))
	}
	fmt.Fprint(a.out, q)
	s, err := readLine(a.in)
	if err != nil || s == "" {
		return "", err
	}
	if n, convErr := strconv.Atoi(s); convErr == nil {
		if n < 1 || n > len(repos) {
			return "", errors.New(t("ungültige Repository-Nummer", "invalid repository number"))
		}
		return repos[n-1], nil
	}
	return s, nil
}

// manualSource asks for the storage account of the repository at loc and
// for its password or recovery key, as the recovery sheet lists them.
// The server's key of an SFTP server or hardened repository is not asked
// for: without BACKUPZIT_SFTP_HOSTKEY or BACKUPZIT_HARDENED_FINGERPRINT
// the program shows the key the server presents (openSource).
func (a asker) manualSource(loc string) (recovery.Source, error) {
	loc = strings.TrimSpace(loc)
	var m recovery.Manual
	var err error
	ask := func(dst *string, hidden bool, question, env string) {
		if err != nil {
			return
		}
		if hidden {
			*dst, err = a.hidden(question, env)
		} else {
			*dst, err = a.line(question, env)
		}
	}
	userInURL := func(scheme string) bool {
		host, _, _ := strings.Cut(strings.TrimPrefix(loc, scheme), "/")
		return strings.Contains(host, "@")
	}
	storagePassword := t("Speicher-Passwort: ", "Storage password: ")
	switch {
	case strings.HasPrefix(loc, "smb://"):
		if !userInURL("smb://") {
			ask(&m.User, false, t("Speicher-Benutzer: ", "Storage user: "), "")
		}
		ask(&m.Password, true, storagePassword, "BACKUPZIT_SMB_PASSWORD")
		if a.getenv("BACKUPZIT_SMB_PASSWORD") == "" { // asked: ask for the domain too
			ask(&m.SMBDomain, false, t("SMB-Domäne (Enter für keine): ", "SMB domain (Enter for none): "), "BACKUPZIT_SMB_DOMAIN")
		} else {
			m.SMBDomain = a.getenv("BACKUPZIT_SMB_DOMAIN")
		}
	case strings.HasPrefix(loc, "sftp://"):
		if !userInURL("sftp://") {
			ask(&m.User, false, t("Speicher-Benutzer: ", "Storage user: "), "")
		}
		m.SFTPKeyFile = a.getenv("BACKUPZIT_SFTP_KEY")
		if m.SFTPKeyFile == "" {
			ask(&m.Password, true, t("Speicher-Passwort (Enter für eine SSH-Schlüsseldatei): ", "Storage password (Enter for an SSH key file): "), "BACKUPZIT_SFTP_PASSWORD")
			if m.Password == "" {
				ask(&m.SFTPKeyFile, false, t("SSH-Schlüsseldatei: ", "SSH key file: "), "")
			}
		}
		m.SFTPHostKey = a.getenv("BACKUPZIT_SFTP_HOSTKEY")
	case strings.HasPrefix(loc, "s3://"):
		ask(&m.User, false, t("S3-Zugriffsschlüssel: ", "S3 access key: "), "BACKUPZIT_S3_ACCESS_KEY")
		ask(&m.Password, true, t("S3-Geheimschlüssel: ", "S3 secret key: "), "BACKUPZIT_S3_SECRET_KEY")
		if a.getenv("BACKUPZIT_S3_SECRET_KEY") == "" {
			ask(&m.S3Region, false, t("S3-Region (Enter für die Standardregion): ", "S3 region (Enter for the default): "), "BACKUPZIT_S3_REGION")
		} else {
			m.S3Region = a.getenv("BACKUPZIT_S3_REGION")
		}
	case strings.HasPrefix(loc, "azure://"):
		if m.Password = a.getenv("BACKUPZIT_AZURE_SAS"); m.Password == "" {
			ask(&m.Password, true, t("Azure-Kontoschlüssel oder SAS-Token: ", "Azure account key or SAS token: "), "BACKUPZIT_AZURE_KEY")
		}
	case strings.HasPrefix(loc, "hardened://"):
		ask(&m.Password, true, t("Zugriffsschlüssel des gehärteten Repositorys: ", "Access key of the hardened repository: "), "BACKUPZIT_HARDENED_KEY")
		m.HardenedFingerprint = a.getenv("BACKUPZIT_HARDENED_FINGERPRINT")
	}
	var password string
	ask(&password, true, t("Repository-Passwort oder Wiederherstellungsschlüssel: ", "Repository password or recovery key: "), "BACKUPZIT_PASSWORD")
	if err != nil {
		return recovery.Source{}, err
	}
	return recovery.ManualSource(loc, password, m), nil
}

// openSource opens the repository. An SFTP server or hardened repository
// whose key no one pinned (a location typed in, without the key in the
// environment) shows its key: the administrator compares it with the
// recovery sheet and trusts it for this restore only by typing yes.
func openSource(ctx context.Context, a asker, src recovery.Source) (*recovery.Session, error) {
	session, err := recovery.Open(ctx, src)
	if u, ok := recovery.UnpinnedKey(src, err); ok {
		trusted, terr := a.trust(u)
		if terr != nil || !trusted {
			return nil, errors.Join(errors.New(t("nicht vertraut; es wurde nichts geöffnet", "not trusted; nothing was opened")), terr)
		}
		session, err = recovery.Open(ctx, u.Pin(src))
	}
	if errors.Is(err, recovery.ErrPassword) {
		// The engine says the same in English, twice: the sentence alone.
		return nil, wrongKeyError{err}
	}
	return session, err
}

// wrongKeyError is a wrong password or recovery key, said in the language
// of the medium; errors.Is still finds recovery.ErrPassword in it.
type wrongKeyError struct{ err error }

func (e wrongKeyError) Error() string {
	return t("Das Passwort bzw. der Wiederherstellungsschlüssel stimmt nicht", "The password or recovery key is wrong")
}

func (e wrongKeyError) Unwrap() error { return e.err }

// trust shows a server key no one pinned and asks whether to trust it.
// Only "yes" trusts (in every language, as ERASE confirms the erase).
func (a asker) trust(u recovery.Unpinned) (bool, error) {
	if u.Kind == "hardened" {
		fmt.Fprint(a.out, tf("Das gehärtete Repository %s hat das Zertifikat %s gezeigt.\nVergleichen Sie es mit dem Wiederherstellungsblatt (BACKUPZIT_HARDENED_FINGERPRINT) oder auf dem Server: backupzit-repo fingerprint\n",
			"The hardened repository %s presented the certificate %s.\nCompare it with the recovery sheet (BACKUPZIT_HARDENED_FINGERPRINT) or on the server: backupzit-repo fingerprint\n", u.Host, u.Fingerprint))
	} else {
		fmt.Fprint(a.out, tf("Der SFTP-Server %s hat den Host-Schlüssel %s (%s) gezeigt.\nVergleichen Sie ihn mit dem Wiederherstellungsblatt (BACKUPZIT_SFTP_HOSTKEY) oder auf dem Server: ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub\n",
			"The SFTP server %s presented the host key %s (%s).\nCompare it with the recovery sheet (BACKUPZIT_SFTP_HOSTKEY) or on the server: ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub\n", u.Host, u.Fingerprint, u.KeyType))
	}
	fmt.Fprint(a.out, t("Für diese Wiederherstellung vertrauen? yes eingeben: ", "Trust it for this restore? Type yes: "))
	s, err := readLine(a.in)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(s, "yes"), nil
}
