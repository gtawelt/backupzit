//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/max-zit/backupzit/internal/backend"
	"github.com/max-zit/backupzit/internal/recovery"
	"github.com/max-zit/backupzit/internal/repo"
	"github.com/max-zit/backupzit/internal/testutil"
)

// fakeAsker answers the lines from input and the secrets from secrets (by
// the variable that could have given them), with env as the environment.
// asked records every secret asked for.
func fakeAsker(input string, env, secrets map[string]string, out io.Writer) (asker, *[]string) {
	var asked []string
	return asker{
		in:     bufio.NewReader(strings.NewReader(input)),
		out:    out,
		getenv: func(k string) string { return env[k] },
		secret: func(_ io.Writer, _ string, name string) (string, error) {
			asked = append(asked, name)
			v, ok := secrets[name]
			if !ok {
				return "", errors.New("no terminal")
			}
			return v, nil
		},
	}, &asked
}

func TestChooseLocation(t *testing.T) {
	repos := []string{"/mnt/sdb1/backups/pc1_1a2b", "/mnt/sdc/bzrepo"}
	for _, c := range []struct {
		input, want string
		repos       []string
		fail        bool
	}{
		{"2\n", "/mnt/sdc/bzrepo", repos, false},
		{" sftp://nas/backups/pc1 \n", "sftp://nas/backups/pc1", repos, false},
		{"\n", "", repos, false}, // Enter alone: stop
		{"3\n", "", repos, true},
		{"1\n", "", nil, true},
		{"/srv/repo\n", "/srv/repo", nil, false},
		{"", "", nil, true}, // no input at all
	} {
		var out bytes.Buffer
		a, _ := fakeAsker(c.input, nil, nil, &out)
		got, err := a.chooseLocation(c.repos)
		if got != c.want || (err != nil) != c.fail {
			t.Errorf("%q with %d repositories: %q, %v", c.input, len(c.repos), got, err)
		}
		if len(c.repos) > 0 && !strings.Contains(out.String(), "  2) /mnt/sdc/bzrepo\n") {
			t.Errorf("repositories not listed: %q", out.String())
		}
	}
}

// What the recovery sheet lists is asked for, the secrets hidden, and each
// value in its environment variable is taken without asking.
func TestManualSourceAsks(t *testing.T) {
	for _, c := range []struct {
		name, loc, input string
		env, secrets     map[string]string
		want             recovery.Source
		asked            []string
	}{
		{name: "folder", loc: "/mnt/sdb1/pc1",
			secrets: map[string]string{"BACKUPZIT_PASSWORD": "rk"},
			want:    recovery.Source{Location: "/mnt/sdb1/pc1", Password: "rk"},
			asked:   []string{"BACKUPZIT_PASSWORD"}},
		{name: "smb", loc: "smb://nas/share/pc1", input: "backup\nOFFICE\n",
			secrets: map[string]string{"BACKUPZIT_SMB_PASSWORD": "pw", "BACKUPZIT_PASSWORD": "rk"},
			want: recovery.Source{Location: "smb://backup@nas/share/pc1", Password: "rk",
				Options: backend.Options{SMBPassword: "pw", SMBDomain: "OFFICE"}},
			asked: []string{"BACKUPZIT_SMB_PASSWORD", "BACKUPZIT_PASSWORD"}},
		{name: "smb from the environment", loc: "smb://admin@nas/share",
			env: map[string]string{"BACKUPZIT_SMB_PASSWORD": "pw", "BACKUPZIT_SMB_DOMAIN": "CORP", "BACKUPZIT_PASSWORD": "rk"},
			want: recovery.Source{Location: "smb://admin@nas/share", Password: "rk",
				Options: backend.Options{SMBPassword: "pw", SMBDomain: "CORP"}}},
		{name: "sftp with password", loc: "sftp://backup@nas/backups",
			secrets: map[string]string{"BACKUPZIT_SFTP_PASSWORD": "pw", "BACKUPZIT_PASSWORD": "rk"},
			env:     map[string]string{"BACKUPZIT_SFTP_HOSTKEY": "SHA256:host"},
			want: recovery.Source{Location: "sftp://backup@nas/backups", Password: "rk",
				Options: backend.Options{SFTPPassword: "pw", SFTPHostKey: "SHA256:host"}},
			asked: []string{"BACKUPZIT_SFTP_PASSWORD", "BACKUPZIT_PASSWORD"}},
		{name: "sftp with key file", loc: "sftp://nas/backups", input: "backup\n/root/id_ed25519\n",
			secrets: map[string]string{"BACKUPZIT_SFTP_PASSWORD": "", "BACKUPZIT_PASSWORD": "rk"},
			want: recovery.Source{Location: "sftp://backup@nas/backups", Password: "rk",
				Options: backend.Options{SFTPKeyFile: "/root/id_ed25519"}}},
		{name: "s3", loc: "s3://s3.example.com/bucket/pc1", input: "AKIA\neu-central-1\n",
			secrets: map[string]string{"BACKUPZIT_S3_SECRET_KEY": "secret", "BACKUPZIT_PASSWORD": "rk"},
			want: recovery.Source{Location: "s3://s3.example.com/bucket/pc1", Password: "rk",
				Options: backend.Options{S3AccessKey: "AKIA", S3SecretKey: "secret", S3Region: "eu-central-1"}}},
		{name: "azure sas from the environment", loc: "azure://acct/c",
			env:     map[string]string{"BACKUPZIT_AZURE_SAS": "sv=1&sig=x"},
			secrets: map[string]string{"BACKUPZIT_PASSWORD": "rk"},
			want:    recovery.Source{Location: "azure://acct/c", Password: "rk", Options: backend.Options{AzureSAS: "sv=1&sig=x"}},
			asked:   []string{"BACKUPZIT_PASSWORD"}},
		{name: "hardened", loc: "hardened://repo:8500/pc1",
			secrets: map[string]string{"BACKUPZIT_HARDENED_KEY": "bzr_key", "BACKUPZIT_PASSWORD": "rk"},
			want:    recovery.Source{Location: "hardened://repo:8500/pc1", Password: "rk", Options: backend.Options{HardenedKey: "bzr_key"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, asked := fakeAsker(c.input, c.env, c.secrets, io.Discard)
			got, err := a.manualSource(c.loc)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("got  %+v\nwant %+v", got, c.want)
			}
			if c.asked != nil && strings.Join(*asked, ",") != strings.Join(c.asked, ",") {
				t.Errorf("asked for %v, want %v", *asked, c.asked)
			}
			if rest, _ := a.in.ReadString('\n'); rest != "" {
				t.Errorf("input left over: %q", rest)
			}
		})
	}
	// No terminal and nothing in the environment: an error, no guess.
	a, _ := fakeAsker("", nil, nil, io.Discard)
	if _, err := a.manualSource("/mnt/sdb1/pc1"); err == nil {
		t.Error("opened without a password")
	}
}

// A server key no one pinned is shown, and trusted only with "yes": then
// the repository opens with the key pinned. Anything else opens nothing.
func TestOpenSourceAsksToTrustTheServer(t *testing.T) {
	ctx := context.Background()
	const pass = "recovery-key"
	sftpSrv, err := testutil.StartSFTPServer("backup", "sftp-pw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sftpSrv.Close() })
	hardSrv, err := testutil.StartHardened(filepath.Join(t.TempDir(), "hardened"), 7)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(hardSrv.Close)
	for _, c := range []struct {
		name string
		src  recovery.Source
		pin  string // the key the server presents
		show string
	}{
		{"sftp", recovery.Source{Location: "sftp://backup@" + sftpSrv.Addr + "/pc1", Password: pass,
			Options: backend.Options{SFTPPassword: "sftp-pw"}}, sftpSrv.Fingerprint, "ssh-keygen -lf"},
		{"hardened", recovery.Source{Location: "hardened://" + hardSrv.Host + "/pc1", Password: pass,
			Options: backend.Options{HardenedKey: hardSrv.Key}}, hardSrv.Fingerprint, "backupzit-repo fingerprint"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pinned := c.src
			pinned.Options.SFTPHostKey, pinned.Options.HardenedFingerprint = "", ""
			if c.name == "sftp" {
				pinned.Options.SFTPHostKey = c.pin
			} else {
				pinned.Options.HardenedFingerprint = c.pin
			}
			be, err := backend.Open(ctx, pinned.Location, pinned.Options)
			if err != nil {
				t.Fatal(err)
			}
			r, err := repo.Init(ctx, be, repo.Password(pass))
			if err != nil {
				t.Fatal(err)
			}
			_ = r.Close()

			for _, answer := range []string{"no\n", "ja\n", ""} {
				var out bytes.Buffer
				a, _ := fakeAsker(answer, nil, nil, &out)
				if s, err := openSource(ctx, a, c.src); err == nil || !strings.Contains(err.Error(), "not trusted") {
					if s != nil {
						_ = s.Close()
					}
					t.Errorf("answer %q: %v", answer, err)
				}
				if !strings.Contains(out.String(), c.pin) || !strings.Contains(out.String(), c.show) {
					t.Errorf("the key to compare is not shown: %q", out.String())
				}
			}
			a, _ := fakeAsker("yes\n", nil, nil, io.Discard)
			s, err := openSource(ctx, a, c.src)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.Source != pinned {
				t.Errorf("opened %+v, want the key pinned: %+v", s.Source, pinned)
			}
		})
	}
}

// A wrong recovery key says so in the language of the medium.
func TestOpenSourceWrongKey(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	be, err := backend.OpenLocal(dir)
	if err != nil {
		t.Fatal(err)
	}
	r, err := repo.Init(ctx, be, repo.Password("right"))
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	a, _ := fakeAsker("", nil, nil, io.Discard)
	_, err = openSource(ctx, a, recovery.Source{Location: dir, Password: "wrong"})
	if !errors.Is(err, recovery.ErrPassword) || err.Error() != "The password or recovery key is wrong" {
		t.Errorf("got %v", err)
	}
}

func TestChooseSourceAccessAndRepo(t *testing.T) {
	a, _ := fakeAsker("", nil, nil, io.Discard)
	if _, _, err := chooseSource(a, "/media/usb/backupzit/x.bzaccess", "/mnt/sdb1/pc1", 0); err == nil {
		t.Error("--access and --repo together accepted")
	}
	// --repo alone: the recovery sheet, no access package is looked for.
	a, _ = fakeAsker("", map[string]string{"BACKUPZIT_PASSWORD": "rk"}, nil, io.Discard)
	src, cleanup, err := chooseSource(a, "", "/mnt/sdb1/pc1", 0)
	cleanup()
	if err != nil || src != (recovery.Source{Location: "/mnt/sdb1/pc1", Password: "rk"}) {
		t.Errorf("--repo: %+v, %v", src, err)
	}
}
