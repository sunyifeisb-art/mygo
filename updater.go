//go:build !js

package mygo

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/internal/update"
)

// Set by `mygo build` with -ldflags -X when mygo.config.ts configures updates:
// the manifest of this build's target, or with a tag prefix on GitHub its
// feed in the newest tagged release (update.TaggedFeed), and the public key
// updates must be signed with.
var (
	packageUpdateFeed string
	packageUpdateKey  string
)

// startExe is the executable the app started from. On Linux, os.Executable
// reports the old file once an update replaced it.
var startExe, _ = os.Executable()

// UpdaterModule installs new versions of the app, which `mygo build`
// publishes when mygo.config.ts configures updates: signed archives and a
// manifest per platform. Use the Updater singleton:
//
//	update, err := mygo.Updater.Check(ctx)
//	if err == nil && update != nil {
//		if err := update.Install(ctx, nil); err == nil {
//			mygo.App.Relaunch()
//		}
//	}
type UpdaterModule struct{}

// Updater installs new versions of the app.
var Updater = &UpdaterModule{}

// prereleases is set while Check offers prereleases (SetPrereleases), from
// the release prereleaseTag names (SetPrereleaseTag).
var (
	prereleases   atomic.Bool
	prereleaseTag atomic.Pointer[string]
)

// ErrUpdatesDisabled is returned by Check for builds without updates:
// development builds, and builds of apps without updates in mygo.config.ts.
var ErrUpdatesDisabled = errors.New("mygo: updates are not enabled for this build")

// Update is a newer version of the app, found by Updater.Check.
type Update struct {
	// Version of the update, and its release notes in Markdown.
	Version string
	Notes   string
	// Date is when the update was built.
	Date time.Time
	// Older reports that Version comes before the running one: only
	// CheckAny finds such an update.
	Older bool

	manifest update.Manifest
	key      string
	// current is the version that Check compared with, which delta updates
	// update.
	current string
}

// Enabled reports whether the app can update itself: it was built with
// updates and can write where it is installed. Apps installed by a package
// manager, such as a .deb in /opt, are updated by it instead.
func (u *UpdaterModule) Enabled() bool {
	if packageUpdateFeed == "" || packageUpdateKey == "" || IsDev() {
		return false
	}
	target, err := installTarget()
	if err != nil {
		return false
	}
	probe, err := os.MkdirTemp(filepath.Dir(target), ".mygo-update-")
	if err != nil {
		return false
	}
	os.Remove(probe)
	return true
}

// Check asks the update feed for a version newer than the running one and
// returns it, or nil when the app is up to date.
func (u *UpdaterModule) Check(ctx context.Context) (*Update, error) {
	if !u.Enabled() {
		return nil, ErrUpdatesDisabled
	}
	return checkUpdate(ctx, packageUpdateFeed, packageUpdateKey, App.Version(), checkOptions{pre: prereleases.Load(), tag: prereleaseFrom()})
}

// CheckAny is Check that also returns a version older than the running
// one, its Older set, and nil only when it is the one running: for the
// users who leave the prereleases and go back to the release. The app
// asks them first.
func (u *UpdaterModule) CheckAny(ctx context.Context) (*Update, error) {
	if !u.Enabled() {
		return nil, ErrUpdatesDisabled
	}
	return checkUpdate(ctx, packageUpdateFeed, packageUpdateKey, App.Version(), checkOptions{pre: prereleases.Load(), tag: prereleaseFrom(), older: true})
}

// checkOptions are what a check offers: prereleases, from the release
// tagged tag when it is not empty, and versions older than the running one.
type checkOptions struct {
	pre   bool
	tag   string
	older bool
}

// SetPrereleases makes Check offer prereleases too, such as 1.3.0-beta.1,
// for the users of an app who chose its beta: with updates on GitHub,
// Check then reads the release of the highest version that is not a
// draft, through the GitHub API (usually one request a check), so that a
// release newer than the prereleases is offered too. Check never offers a
// version older than the running one, so turning it off waits for the
// release after the prerelease the app runs. Updates of updates.url are
// the manifest the server has, whichever is set. It is off at launch; the
// app keeps the user's choice and sets it again. It may be called from
// any goroutine.
func (u *UpdaterModule) SetPrereleases(on bool) { prereleases.Store(on) }

// Prereleases reports whether Check offers prereleases (SetPrereleases).
func (u *UpdaterModule) Prereleases() bool { return prereleases.Load() }

// SetPrereleaseTag has Check, with prereleases on and updates on GitHub,
// take the newest prerelease from the manifests that the release tagged
// tag holds, each prerelease's put over those before, rather than from a
// list of the releases: the manifest is a small file that mirrors
// (SetMirrors) carry, where many refuse the GitHub API, and GitHub limits
// how often a network may ask it. Check takes the latest release instead
// when that is newer, or when tag holds no manifest. The empty tag, the
// default, lists the releases.
func (u *UpdaterModule) SetPrereleaseTag(tag string) { prereleaseTag.Store(&tag) }

func prereleaseFrom() string {
	if p := prereleaseTag.Load(); p != nil {
		return *p
	}
	return ""
}

func checkUpdate(ctx context.Context, feed, key, current string, opts checkOptions) (*Update, error) {
	m, err := findManifest(ctx, feed, opts)
	if err != nil {
		return nil, fmt.Errorf("mygo: checking for updates: %w", err)
	}
	newer := update.Compare(m.Version, current)
	if newer == 0 || newer < 0 && !opts.older {
		return nil, nil
	}
	up := &Update{Version: m.Version, Notes: m.Notes, Older: newer < 0, manifest: m, key: key, current: current}
	up.Date, _ = time.Parse(time.RFC3339, m.Date)
	return up, nil
}

// findManifest returns the manifest of the version that feed offers.
func findManifest(ctx context.Context, feed string, opts checkOptions) (update.Manifest, error) {
	if opts.pre && opts.tag != "" {
		if tagged, ok := update.FeedOfTag(feed, opts.tag); ok {
			return newestManifest(ctx, feed, tagged)
		}
	}
	resolve := update.ResolveFeed
	if opts.pre {
		resolve = update.ResolvePrereleaseFeed
	}
	feed, err := resolve(ctx, feed, httpGet)
	if err != nil {
		return update.Manifest{}, err
	}
	return getManifest(ctx, feed)
}

// newestManifest returns the newer of the manifests of feed, the releases',
// and pre, the prereleases', which may not be there. Both are asked at
// once, as a check waits on slow networks.
func newestManifest(ctx context.Context, feed, pre string) (update.Manifest, error) {
	type answer struct {
		m   update.Manifest
		err error
	}
	prerelease := make(chan answer, 1)
	go func() {
		m, err := getManifest(ctx, pre)
		prerelease <- answer{m, err}
	}()
	var release answer
	if feed, err := update.ResolveFeed(ctx, feed, httpGet); err != nil {
		release.err = err
	} else {
		release.m, release.err = getManifest(ctx, feed)
	}
	p := <-prerelease
	var status *statusError
	none := errors.As(p.err, &status) && status.code == http.StatusNotFound
	switch {
	case p.err != nil && !none:
		return update.Manifest{}, p.err
	case release.err != nil:
		return update.Manifest{}, release.err
	case none || update.Compare(release.m.Version, p.m.Version) >= 0:
		return release.m, nil
	}
	return p.m, nil
}

// getManifest fetches the manifest at url.
func getManifest(ctx context.Context, url string) (update.Manifest, error) {
	var m update.Manifest
	body, err := httpGet(ctx, url)
	if err != nil {
		return m, err
	}
	defer body.Close()
	if err := json.UnmarshalRead(io.LimitReader(body, update.MaxManifestSize), &m); err != nil {
		return m, err
	}
	if m.Version == "" || m.URL == "" || m.Signature == "" {
		return m, errors.New("incomplete manifest")
	}
	return m, nil
}

// Install downloads the update, checks that it is signed with the app's
// key and replaces the app with it; progress, when not nil, is called with
// the bytes downloaded so far. When the update has a delta for the running
// version, only the delta is downloaded, unless it fails to make the new
// version: the whole update is downloaded then, and the progress starts
// over. The running app is not affected: the new version runs after
// App.Relaunch, or at the next launch.
//
// The app must be able to write where it is installed: a bundle in
// /Applications of an administrator, or an app directory the user owns on
// Linux and Windows. Apps installed by a package manager are updated by it.
func (up *Update) Install(ctx context.Context, progress func(downloaded, total int64)) error {
	target, err := installTarget()
	if err != nil {
		return err
	}
	if err := installUpdate(ctx, up.manifest, up.key, up.current, target, progress); err != nil {
		return fmt.Errorf("mygo: installing the update: %w", err)
	}
	if runtime.GOOS == "linux" {
		// install.sh registered the desktop entry of the version it installed.
		if err := update.RefreshDesktopEntry(target, filepath.Base(startExe)); err != nil {
			log.Printf("mygo: registering the desktop entry of the update: %v", err)
		}
	}
	return nil
}

// installTarget returns what an update replaces: the app bundle on macOS,
// the directory of the executable elsewhere.
func installTarget() (string, error) {
	exe := startExe
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	if runtime.GOOS == "darwin" {
		bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
		if !strings.HasSuffix(bundle, ".app") {
			return "", errors.New("mygo: only app bundles can update themselves")
		}
		return bundle, nil
	}
	if os.Getenv("APPIMAGE") != "" {
		return "", errors.New("mygo: AppImages cannot update themselves")
	}
	return filepath.Dir(exe), nil
}

// installUpdate installs the version of m in place of target, the app of
// version current: from its delta for current when there is one, else, or
// when the delta fails, from its archive.
func installUpdate(ctx context.Context, m update.Manifest, key, current, target string, progress func(downloaded, total int64)) error {
	pub, err := update.ParsePublicKey(key)
	if err != nil {
		return err
	}
	// Next to the app, so that it can be renamed into place.
	work, err := os.MkdirTemp(filepath.Dir(target), "."+filepath.Base(target)+".update-")
	if err != nil {
		return fmt.Errorf("cannot write next to the app: %w", err)
	}
	staged := false
	defer func() {
		if !staged {
			os.RemoveAll(work)
		}
	}()
	unpacked := filepath.Join(work, "app")
	swap := swapFiles
	if runtime.GOOS == "darwin" {
		swap = func(dir, target string) error {
			err := stageBundle(work, dir, target)
			staged = err == nil
			return err
		}
	}

	if d := m.Delta(current); d != nil {
		err := applyDelta(ctx, *d, pub, m.Version, target, work, unpacked, progress)
		if err == nil {
			return swap(unpacked, target)
		}
		if ctx.Err() != nil {
			return err
		}
		log.Printf("mygo: downloading the whole update, as its delta update failed: %v", err)
		if err := os.RemoveAll(unpacked); err != nil {
			return err
		}
	}

	if m.Size <= 0 || m.Size > update.MaxArchiveSize {
		return fmt.Errorf("invalid size %d", m.Size)
	}
	archive := filepath.Join(work, "update.tar.gz")
	if err := download(ctx, m.URL, m.Size, m.Signature, pub, archive, progress); err != nil {
		return err
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	err = update.ExtractArchive(f, unpacked)
	f.Close()
	if err != nil {
		return err
	}
	return swap(unpacked, target)
}

// applyDelta downloads the delta d into work and makes the new version of
// the app at target from it, in dir: its bundle on macOS, in dir too, as
// the bundle of an archive is.
func applyDelta(ctx context.Context, d update.Delta, pub ed25519.PublicKey, version, target, work, dir string, progress func(downloaded, total int64)) error {
	if d.Size <= 0 || d.Size > update.MaxArchiveSize {
		return fmt.Errorf("invalid size %d", d.Size)
	}
	path := filepath.Join(work, "update.delta")
	if err := download(ctx, d.URL, d.Size, d.Signature, pub, path, progress); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if runtime.GOOS == "darwin" {
		if err := os.Mkdir(dir, 0o755); err != nil {
			return err
		}
		dir = filepath.Join(dir, filepath.Base(target))
	}
	return update.ApplyDelta(f, d.Size, d.From, version, target, dir)
}

// download fetches url into the file path and checks its size and
// signature.
func download(ctx context.Context, url string, size int64, signature string, pub ed25519.PublicKey, path string, progress func(downloaded, total int64)) error {
	body, err := httpGet(ctx, url)
	if err != nil {
		return err
	}
	defer body.Close()
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), &progressReader{r: io.LimitReader(body, size+1), total: size, fn: progress})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("downloading: %w", err)
	}
	if n != size {
		return fmt.Errorf("downloaded %d bytes, want %d", n, size)
	}
	return update.Verify(pub, sum.Sum(nil), signature)
}

// stagedUpdate is a new version of the app bundle target, at bundle in
// work, a directory next to target that the update was made in, and the
// helper process that installs it once the app has exited.
type stagedUpdate struct {
	work, bundle, target string
	helper               *exec.Cmd
}

// pendingUpdate is the update that Install staged on macOS. It replaces the
// app's bundle once the app has exited, however it exits: replacing it
// while the app runs moved the bundle of the running app away, the Dock's
// tile of the app followed it, and the new version, opened where the app
// was, got a second tile.
var pendingUpdate atomic.Pointer[stagedUpdate]

// appPid is the process whose exit a staged update waits for: the app's,
// which tests replace.
var appPid = os.Getpid()

// stageBundle leaves the bundle that dir holds to replace target once the
// app has exited, in place of an update staged before.
func stageBundle(work, dir, target string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".app") {
		return errors.New("the update holds no app bundle")
	}
	p := &stagedUpdate{work: work, bundle: filepath.Join(dir, entries[0].Name()), target: target}
	args := []string{"-c", installAfterExit, "mygo-update", strconv.Itoa(appPid), p.target, p.bundle, p.work, p.target}
	if len(os.Args) > 1 {
		args = append(append(args, "--args"), os.Args[1:]...)
	}
	p.helper = exec.Command("/bin/sh", args...)
	if err := p.helper.Start(); err != nil {
		return err
	}
	if old := pendingUpdate.Swap(p); old != nil {
		_ = old.helper.Process.Kill()
		_ = old.helper.Wait()
		_ = os.RemoveAll(old.work)
	}
	return nil
}

// installAfterExit is the script of /bin/sh that installs a staged update:
// with the pid of the app, the target, bundle and work of the update and
// then the arguments of open, it waits for the app to exit, swaps the
// bundles, putting the old one back if the new one cannot be moved in, and
// opens the app again when Relaunch asked for it (relaunchUpdated). Through
// Launch Services, as openBundle, but without -n: the app has exited, and
// the Dock gives the new version the app's tile.
const installAfterExit = `pid=$1 target=$2 new=$3 work=$4
shift 4
trap '' HUP
while kill -0 "$pid" 2>/dev/null; do sleep 0.05; done
if mv "$target" "$work/old"; then
	mv "$new" "$target" || mv "$work/old" "$target"
fi
relaunch=
if [ -e "$work/relaunch" ]; then relaunch=1; fi
rm -rf "$work"
if [ -n "$relaunch" ]; then exec /usr/bin/open "$@"; fi
`

// relaunchUpdated asks the helper of a staged update to open the app once
// it has installed the update, reporting whether there is one.
func relaunchUpdated() bool {
	p := pendingUpdate.Load()
	return p != nil && os.WriteFile(filepath.Join(p.work, "relaunch"), nil, 0o644) == nil
}

// swapFiles replaces the entries of the app directory target with those in
// dir. The running executable is renamed away, which Windows allows, and
// removed at the next launch (cleanUpdateLeftovers).
func swapFiles(dir, target string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("the update is empty")
	}
	suffix := ".old-" + strconv.Itoa(os.Getpid())
	var moved [][2]string // renamed away: old name, new name
	undo := func() {
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.RemoveAll(moved[i][0])
			_ = rename(moved[i][1], moved[i][0])
		}
	}
	for _, e := range entries {
		dst := filepath.Join(target, e.Name())
		if _, err := os.Lstat(dst); err == nil {
			aside := filepath.Join(target, "."+e.Name()+suffix)
			if err := rename(dst, aside); err != nil {
				undo()
				return err
			}
			moved = append(moved, [2]string{dst, aside})
		}
		if err := rename(filepath.Join(dir, e.Name()), dst); err != nil {
			undo()
			return err
		}
	}
	for _, m := range moved {
		_ = os.RemoveAll(m[1])
	}
	return nil
}

// relaunchNow starts the app again; it runs after the quit sequence.
func relaunchNow() {
	if launchedByDev() {
		os.Exit(devRelaunchCode)
	}
	if runtime.GOOS == "darwin" && (relaunchUpdated() || openBundle()) {
		return
	}
	// The executable the app started from, which an update may have
	// replaced.
	cmd := exec.Command(startExe, os.Args[1:]...)
	cmd.Dir = startDir
	if runtime.GOOS != "windows" {
		// GUI executables on Windows have no standard streams to pass on.
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// openBundle starts the app bundle again through Launch Services, as the
// Dock does, reporting whether it did. A child of this process would stay
// in this instance's coalition, which has no app once this instance exits:
// when an app that the new instance started quits, as one a terminal's
// shell ran, loginwindow takes the coalition's other processes for that
// app's and ends them with SIGTERM.
func openBundle() bool {
	bundle, err := installTarget()
	if err != nil {
		return false
	}
	// -n: this instance still runs, and would only be brought forward.
	args := []string{"-n", bundle}
	if len(os.Args) > 1 {
		args = append(append(args, "--args"), os.Args[1:]...)
	}
	return exec.Command("/usr/bin/open", args...).Run() == nil
}

// cleanUpdateLeftovers removes what an update could not remove while the
// previous version ran (Windows keeps running executables).
func cleanUpdateLeftovers() {
	if runtime.GOOS == "darwin" || startExe == "" {
		return
	}
	olds, _ := filepath.Glob(filepath.Join(filepath.Dir(startExe), ".*.old-*"))
	for _, p := range olds {
		_ = os.RemoveAll(p)
	}
}

// httpGet fetches a URL over HTTPS (or plain HTTP from the loopback
// interface, for tests).
//
// A URL on GitHub it cannot reach, as from networks that block it, it
// fetches through each of the mirrors set (SetMirrors) in turn: what it
// fetches is checked against the app's key all the same, so a mirror only
// carries the bytes, and need not be trusted.
func httpGet(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	if mirrorsOnly.Load() && onGitHub(rawURL) && len(mirrorList()) > 0 {
		// The listener chose a mirror: GitHub is not asked at all.
		var err error
		for _, prefix := range mirrorList() {
			var b io.ReadCloser
			if b, err = httpGetOnce(ctx, prefix+rawURL); err == nil || ctx.Err() != nil {
				return b, err
			}
		}
		return nil, err
	}
	body, err := httpGetOnce(ctx, rawURL)
	if err == nil || ctx.Err() != nil || !onGitHub(rawURL) {
		return body, err
	}
	for _, prefix := range mirrorList() {
		if b, merr := httpGetOnce(ctx, prefix+rawURL); merr == nil {
			return b, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

// mirrors are the prefixes a GitHub URL is fetched through when GitHub
// cannot be reached.
var mirrors atomic.Pointer[[]string]

// SetMirrors has updates fetched through each of prefixes in turn, as
// "https://mirror.example/" + the GitHub URL, when GitHub cannot be
// reached, after a few seconds of trying. The updates are verified with
// the app's key whatever they came through.
func (u *UpdaterModule) SetMirrors(prefixes ...string) {
	p := append([]string(nil), prefixes...)
	mirrors.Store(&p)
}

// mirrorsOnly has a GitHub URL fetched through the mirrors alone, never
// from GitHub itself.
var mirrorsOnly atomic.Bool

// SetMirrorsOnly has updates fetched only through the mirrors set, without
// trying GitHub first, as for a listener who chose one: on networks that
// cannot reach GitHub this saves the seconds each request waits on it.
// With no mirror set, GitHub is asked all the same.
func (u *UpdaterModule) SetMirrorsOnly(only bool) {
	mirrorsOnly.Store(only)
}

func mirrorList() []string {
	if p := mirrors.Load(); p != nil {
		return *p
	}
	return nil
}

// onGitHub reports whether rawURL is one of GitHub's, as a release's.
func onGitHub(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	h := u.Hostname()
	return h == "github.com" || h == "api.github.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

// updateClient gives up on a server that does not answer within seconds,
// so that a mirror is tried while the listener still waits, and waits as
// long as it takes for the bytes once they come.
var updateClient = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: 15 * time.Second,
	ForceAttemptHTTP2:     true,
}}

func httpGetOnce(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname())) {
		return nil, fmt.Errorf("refusing to download %s: updates need HTTPS", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	// Not the app's name: GitHub's release assets come from a store that
	// answers 400 to a User-Agent with bytes outside ASCII, as 云音乐, for
	// every file its CDN has not cached yet.
	req.Header.Set("User-Agent", "mygo-updater")
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, &statusError{url: rawURL, status: resp.Status, code: resp.StatusCode}
	}
	return resp.Body, nil
}

// statusError is an answer other than 200 OK.
type statusError struct {
	url, status string
	code        int
}

func (e *statusError) Error() string { return "GET " + e.url + ": " + e.status }

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// progressReader reports how much of a download was read.
type progressReader struct {
	r     io.Reader
	n     int64
	total int64
	fn    func(downloaded, total int64)
	last  time.Time
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	if p.fn != nil && (err != nil || p.n == p.total || time.Since(p.last) > 100*time.Millisecond) {
		p.last = time.Now()
		p.fn(p.n, p.total)
	}
	return n, err
}
