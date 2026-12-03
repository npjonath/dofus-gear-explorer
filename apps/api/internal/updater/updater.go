// Package updater keeps the local SQLite database in sync with the game
// data releases: it detects new releases, reports that an update is
// available, and imports a release on demand (or automatically).
package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"dofusdb/api/internal/game"
	"dofusdb/api/internal/rawdata"
	"dofusdb/api/internal/release"
	"dofusdb/api/internal/store"
)

type Options struct {
	DataDir                string
	FightAssetsFallbackDir string
	Langs                  []string
	ImageSize              int
	CheckInterval          time.Duration
	// AutoUpdate imports new releases as soon as they are detected.
	// When false the updater only reports that an update is available.
	AutoUpdate bool
	KeepCache  bool
}

const (
	StateIdle     = "idle"
	StateChecking = "checking"
	StateUpdating = "updating"
)

// Update steps, in order.
const (
	StepDownload = "download"
	StepParse    = "parse"
	StepImport   = "import"
	StepImages   = "images"
)

type Progress struct {
	Step    string `json:"step"`
	Percent int    `json:"percent"`
	Target  string `json:"target"`
}

type Status struct {
	State         string `json:"state"`
	Channel       string `json:"channel,omitempty"`
	TargetChannel string `json:"targetChannel,omitempty"`
	// Ready is true once a release has been imported and can be served.
	Ready             bool      `json:"ready"`
	InstalledVersion  string    `json:"installedVersion"`
	ImportedAt        string    `json:"importedAt"`
	LatestVersion     string    `json:"latestVersion"`
	LatestPublishedAt string    `json:"latestPublishedAt"`
	LastCheckedAt     string    `json:"lastCheckedAt"`
	UpdateAvailable   bool      `json:"updateAvailable"`
	AutoUpdate        bool      `json:"autoUpdate"`
	Progress          *Progress `json:"progress"`
	Error             string    `json:"error"`
}

// LocalVersionPrefix starts the version of data imported from a local
// directory rather than from a release.
const LocalVersionPrefix = "local-"

var ErrBusy = errors.New("an update is already running")
var ErrChannel = errors.New("unknown or unavailable data channel")

const (
	Stable = "stable"
	Beta   = "beta"
)

type source struct {
	channel string
	store   *store.Store
	client  *release.Client
	dir     string
}

type Updater struct {
	stable *source
	active *source
	beta   *source
	opts   Options
	log    *slog.Logger
	// onLoaded receives the dataset after every successful import.
	onLoaded func(*game.Dataset, *store.Store, string)

	mu            sync.Mutex
	state         string
	progress      *Progress
	lastError     string
	targetChannel string
	ctx           context.Context
	cancel        context.CancelFunc
	jobs          sync.WaitGroup
	// langImportFailed is the release whose language import failed in this
	// process; it is not tried again, so the release checks keep running.
	langImportFailed string
}

func New(st *store.Store, client *release.Client, opts Options, log *slog.Logger, onLoaded func(*game.Dataset, *store.Store, string)) *Updater {
	if opts.ImageSize != 64 {
		opts.ImageSize = 128
	}
	if opts.CheckInterval <= 0 {
		opts.CheckInterval = 6 * time.Hour
	}
	base := &source{store: st, client: client, dir: opts.DataDir}
	if client != nil && client.Repo == release.DefaultRepo {
		base.channel = Stable
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Updater{stable: base, active: base, opts: opts, log: log, onLoaded: onLoaded, state: StateIdle, ctx: ctx, cancel: cancel}
}

// FightAssetsDirs lists the local combat cache, followed by a read-only fallback if configured.
func (u *Updater) FightAssetsDirs() []string {
	primary := filepath.Join(u.opts.DataDir, "fight-assets")
	if fallback := u.opts.FightAssetsFallbackDir; fallback != "" && fallback != primary {
		return []string{primary, fallback}
	}
	return []string{primary}
}

// The archives of a release the fight simulator's images come from.
const (
	spellImagesArchive = "spell_images_96.tar.gz"
	breedImagesArchive = "class_head_images_64.tar.gz"
)

// extractFightImages unpacks the spell icons and class portraits found in a
// directory. Missing archives are not an error: the app shows initials.
func (u *Updater) extractFightImages(src *source, dir string, ds *game.Dataset) error {
	spells, breeds := map[int]bool{}, map[int]bool{}
	for _, sp := range ds.Spells {
		if sp.IconID > 0 {
			spells[sp.IconID] = true
		}
	}
	for _, b := range ds.Breeds {
		// Portraits are numbered by class then sex; the first is kept.
		breeds[b.ID*10] = true
	}
	for _, job := range []struct {
		archive, dest, prefix string
		wanted                map[int]bool
	}{
		{spellImagesArchive, filepath.Join(src.dir, "images", "spells"), "sort_", spells},
		{breedImagesArchive, filepath.Join(src.dir, "images", "breeds"), "Head_", breeds},
	} {
		archive := filepath.Join(dir, job.archive)
		if _, statErr := os.Stat(archive); statErr != nil {
			continue
		}
		count, err := release.ExtractImages(archive, job.dest, job.prefix, job.wanted)
		if err != nil {
			return fmt.Errorf("extract %s: %w", job.archive, err)
		}
		u.log.Info("images extracted", "archive", job.archive, "count", count)
	}
	return nil
}

func (u *Updater) Status() Status {
	st, _ := u.status()
	return st
}

func (u *Updater) status() (Status, *source) {
	u.mu.Lock()
	st := Status{
		State:         u.state,
		Progress:      u.progress,
		Error:         u.lastError,
		AutoUpdate:    u.opts.AutoUpdate,
		Channel:       u.active.channel,
		TargetChannel: u.targetChannel,
	}
	src := u.active
	u.mu.Unlock()

	st.InstalledVersion, _ = src.store.Meta(store.MetaDataVersion)
	st.ImportedAt, _ = src.store.Meta(store.MetaImportedAt)
	st.LatestVersion, _ = src.store.Meta(store.MetaLatestVersion)
	st.LatestPublishedAt, _ = src.store.Meta(store.MetaLatestPublishedAt)
	st.LastCheckedAt, _ = src.store.Meta(store.MetaLastCheckedAt)
	st.Ready = st.InstalledVersion != ""
	st.UpdateAvailable = st.LatestVersion != "" && st.LatestVersion != st.InstalledVersion
	return st, src
}

func (u *Updater) begin(state, target string, expected *source) (*source, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if err := u.ctx.Err(); err != nil {
		return nil, err
	}
	if u.state != StateIdle || expected != nil && u.active != expected {
		return nil, ErrBusy
	}
	u.state = state
	u.lastError = ""
	u.targetChannel = target
	u.jobs.Add(1)
	return u.active, nil
}

func (u *Updater) end(err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.state = StateIdle
	u.progress = nil
	if err != nil {
		u.lastError = err.Error()
	} else {
		u.targetChannel = ""
	}
	u.jobs.Done()
}

func (u *Updater) setProgress(step string, percent int, target string) {
	u.mu.Lock()
	u.progress = &Progress{Step: step, Percent: percent, Target: target}
	u.mu.Unlock()
}

// Check asks GitHub for the latest release and records it.
func (u *Updater) Check(ctx context.Context) (Status, error) {
	return u.check(ctx, nil)
}

func (u *Updater) check(ctx context.Context, expected *source) (Status, error) {
	src, err := u.begin(StateChecking, "", expected)
	if err != nil {
		return u.Status(), err
	}
	rel, err := src.client.Latest(ctx)
	if err == nil {
		err = recordLatest(src, rel)
	}
	// The installed data keeps working offline. Only the caller gets the check error.
	u.end(nil)
	return u.Status(), err
}

func recordLatest(src *source, rel *release.Release) error {
	if err := src.store.SetMeta(store.MetaLatestVersion, rel.Tag); err != nil {
		return err
	}
	if err := src.store.SetMeta(store.MetaLatestPublishedAt, rel.PublishedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	return src.store.SetMeta(store.MetaLastCheckedAt, time.Now().UTC().Format(time.RFC3339))
}

// StartUpdate imports a release in the background. An empty tag means the
// latest release. Progress is reported through Status.
func (u *Updater) StartUpdate(tag string) error {
	return u.startUpdate(tag, nil)
}

func (u *Updater) startUpdate(tag string, expected *source) error {
	src, err := u.begin(StateUpdating, "", expected)
	if err != nil {
		return err
	}
	go func() {
		err := u.update(u.ctx, src, tag)
		if err != nil {
			u.log.Error("data update failed", "error", err)
		}
		u.end(err)
	}()
	return nil
}

// Update imports a release and waits for it to finish.
func (u *Updater) Update(ctx context.Context, tag string) error {
	src, err := u.begin(StateUpdating, "", nil)
	if err != nil {
		return err
	}
	err = u.update(ctx, src, tag)
	u.end(err)
	return err
}

func (u *Updater) update(ctx context.Context, src *source, tag string) error {
	var rel *release.Release
	var err error
	if tag == "" {
		rel, err = src.client.Latest(ctx)
		if err == nil {
			err = recordLatest(src, rel)
		}
	} else {
		rel, err = src.client.ByTag(ctx, tag)
	}
	if err != nil {
		return fmt.Errorf("find release: %w", err)
	}
	u.log.Info("importing game data", "version", rel.Tag)

	cacheDir := filepath.Join(src.dir, "cache", rel.Tag)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}

	names := append([]string{}, rawdata.DataFiles...)
	for _, lang := range u.opts.Langs {
		names = append(names, rawdata.LangFile(lang))
	}
	var assets []release.Asset
	var totalBytes int64
	for _, name := range names {
		asset, ok := rel.Asset(name)
		if !ok {
			return fmt.Errorf("release %s has no %s", rel.Tag, name)
		}
		assets = append(assets, asset)
		totalBytes += asset.Size
	}

	var doneBytes int64
	for _, asset := range assets {
		base := doneBytes
		err := src.client.Download(ctx, asset, filepath.Join(cacheDir, asset.Name), func(written int64) {
			u.setProgress(StepDownload, percent(base+written, totalBytes), rel.Tag)
		})
		if err != nil {
			return err
		}
		doneBytes += asset.Size
	}

	ds, err := u.parseDir(cacheDir, rel.Tag)
	if err != nil {
		return err
	}
	if err := u.downloadIcons(ctx, src, rel, cacheDir, ds); err != nil {
		return err
	}
	if err := u.commit(ctx, src, ds); err != nil {
		return err
	}

	if !u.opts.KeepCache {
		_ = os.RemoveAll(filepath.Join(src.dir, "cache"))
	}
	u.log.Info("game data imported", "version", rel.Tag)
	return nil
}

// ImportLocal imports release files already present in a directory, such as
// the output of a local doduda run. Icons are taken from an
// items_images_<size>.tar.gz archive in the same directory when there is one.
func (u *Updater) ImportLocal(ctx context.Context, dir, version string) error {
	src, err := u.begin(StateUpdating, "", nil)
	if err != nil {
		return err
	}
	err = u.importLocal(ctx, src, dir, version)
	u.end(err)
	return err
}

func (u *Updater) importLocal(ctx context.Context, src *source, dir, version string) error {
	ds, err := u.parseDir(dir, version)
	if err != nil {
		return err
	}
	for _, size := range []int{u.opts.ImageSize, 128, 64} {
		archive := filepath.Join(dir, fmt.Sprintf("items_images_%d.tar.gz", size))
		if _, statErr := os.Stat(archive); statErr == nil {
			if err := u.extractIcons(src, archive, ds, size); err != nil {
				return err
			}
			break
		}
	}
	if err := u.extractFightImages(src, dir, ds); err != nil {
		return err
	}
	return u.commit(ctx, src, ds)
}

func (u *Updater) parseDir(dir, version string) (*game.Dataset, error) {
	u.setProgress(StepParse, 0, version)
	ds, err := rawdata.Parse(dir, version, u.opts.Langs)
	if err != nil {
		return nil, fmt.Errorf("parse release: %w", err)
	}
	return ds, nil
}

func (u *Updater) commit(ctx context.Context, src *source, ds *game.Dataset) error {
	u.setProgress(StepImport, 0, ds.Version)
	if err := src.store.Import(ctx, ds, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return fmt.Errorf("import into SQLite: %w", err)
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if src == u.active {
		u.publish(ds, src)
	}
	return nil
}

// extractIcons unpacks an icon archive; size is the pixel size it holds.
func (u *Updater) extractIcons(src *source, archive string, ds *game.Dataset, size int) error {
	u.setProgress(StepImages, 90, ds.Version)
	wanted := map[int]bool{}
	for _, it := range ds.Items {
		wanted[it.IconID] = true
	}
	count, err := release.ExtractIcons(archive, filepath.Join(src.dir, "images", "items"), wanted)
	if err != nil {
		return fmt.Errorf("extract icons: %w", err)
	}
	u.log.Info("item icons extracted", "count", count)
	if err := src.store.SetMeta(store.MetaImagesSize, strconv.Itoa(size)); err != nil {
		return err
	}
	return src.store.SetMeta(store.MetaImagesVersion, ds.Version)
}

// iconsOutdated reports whether the icons on disk were imported at another
// size than the one asked for now.
func (u *Updater) iconsOutdated(src *source) bool {
	size, _ := src.store.Meta(store.MetaImagesSize)
	return size != strconv.Itoa(u.opts.ImageSize)
}

// langsMissing reports whether a language asked for has no imported texts.
// Data imported from a local directory is left alone: there is no release
// to download the translations from.
func (u *Updater) langsMissing(ctx context.Context, src *source, version string) bool {
	if strings.HasPrefix(version, LocalVersionPrefix) {
		return false
	}
	have, err := src.store.Languages(ctx)
	if err != nil {
		u.log.Warn("cannot read the imported languages", "error", err)
		return false
	}
	for _, lang := range u.opts.Langs {
		if !slices.Contains(have, lang) {
			return true
		}
	}
	return false
}

func (u *Updater) langImportFailedFor() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.langImportFailed
}

// startLanguageImport imports a release again, in the background, to add
// the languages it lacks. The installed data keeps working meanwhile, so a
// failed import (no network, say) is logged, not reported as a failed
// update, and tried again at the next start.
func (u *Updater) startLanguageImport(version string, expected *source) error {
	src, err := u.begin(StateUpdating, "", expected)
	if err != nil {
		return err
	}
	go func() {
		if err := u.update(u.ctx, src, version); err != nil {
			u.log.Warn("language import failed", "error", err)
			u.mu.Lock()
			u.langImportFailed = version
			u.mu.Unlock()
		}
		u.end(nil)
	}()
	return nil
}

// startIconRefresh downloads the icons of the installed release again, in
// the background, without touching the game data.
func (u *Updater) startIconRefresh(expected *source) error {
	src, err := u.begin(StateUpdating, "", expected)
	if err != nil {
		return err
	}
	go func() {
		// The icons on disk keep working, so a failed refresh (no network,
		// say) is logged and tried again at the next check, not reported as
		// a failed update.
		if err := u.refreshIcons(u.ctx, src); err != nil {
			u.log.Warn("icon refresh failed", "error", err)
		}
		u.end(nil)
	}()
	return nil
}

func (u *Updater) refreshIcons(ctx context.Context, src *source) error {
	ds, err := src.store.Load(ctx)
	if err != nil || ds == nil {
		return err
	}
	rel, err := src.client.ByTag(ctx, ds.Version)
	if err != nil {
		return fmt.Errorf("find release: %w", err)
	}
	cacheDir := filepath.Join(src.dir, "cache", rel.Tag)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return err
	}
	if err := u.downloadIcons(ctx, src, rel, cacheDir, ds); err != nil {
		return err
	}
	if !u.opts.KeepCache {
		_ = os.RemoveAll(filepath.Join(src.dir, "cache"))
	}
	return nil
}

// downloadIcons fetches the icon archive of a release and extracts it. A
// release without the archive is not an error: the app shows slot glyphs.
func (u *Updater) downloadIcons(ctx context.Context, src *source, rel *release.Release, cacheDir string, ds *game.Dataset) error {
	imagesName := fmt.Sprintf("items_images_%d.tar.gz", u.opts.ImageSize)
	imagesAsset, ok := rel.Asset(imagesName)
	if !ok {
		u.log.Warn("release has no item icons archive", "asset", imagesName)
		return nil
	}
	archive := filepath.Join(cacheDir, imagesName)
	err := src.client.Download(ctx, imagesAsset, archive, func(written int64) {
		// Downloading is most of the work of this step.
		u.setProgress(StepImages, percent(written, imagesAsset.Size)*9/10, rel.Tag)
	})
	if err != nil {
		return fmt.Errorf("download icons: %w", err)
	}
	if err := u.extractIcons(src, archive, ds, u.opts.ImageSize); err != nil {
		return err
	}
	// The simulator's images are small next to the item icons: a failed
	// download leaves the app with initials instead, not a failed import.
	for _, name := range []string{spellImagesArchive, breedImagesArchive} {
		asset, ok := rel.Asset(name)
		if !ok {
			u.log.Warn("release has no such archive", "asset", name)
			continue
		}
		if err := src.client.Download(ctx, asset, filepath.Join(cacheDir, name), func(int64) {}); err != nil {
			u.log.Warn("download failed", "asset", name, "error", err)
		}
	}
	return u.extractFightImages(src, cacheDir, ds)
}

func (u *Updater) publish(ds *game.Dataset, src *source) {
	if ds != nil && u.onLoaded != nil {
		u.onLoaded(ds, src.store, src.dir)
	}
}

// Run performs the startup import or check, then checks for new releases
// on every interval until ctx is cancelled.
func (u *Updater) Run(ctx context.Context) {
	cycle := func() {
		st, src := u.status()
		if st.State != StateIdle {
			return
		}
		if !st.Ready {
			if err := u.startUpdate("", src); err != nil && !errors.Is(err, ErrBusy) {
				u.log.Error("cannot start the initial import", "error", err)
			}
			return
		}
		// Languages asked for since the last import (a new default, say) are
		// imported from the release already installed, without upgrading it.
		if u.langsMissing(ctx, src, st.InstalledVersion) && u.langImportFailedFor() != st.InstalledVersion {
			if err := u.startLanguageImport(st.InstalledVersion, src); err != nil && !errors.Is(err, ErrBusy) {
				u.log.Error("cannot start the language import", "error", err)
			}
			return
		}
		// Icons imported at another size are fetched again; the data stays.
		if u.iconsOutdated(src) {
			if err := u.startIconRefresh(src); err != nil && !errors.Is(err, ErrBusy) {
				u.log.Error("cannot start the icon refresh", "error", err)
			}
			return
		}
		st, err := u.check(ctx, src)
		if err != nil {
			if !errors.Is(err, ErrBusy) {
				u.log.Warn("release check failed", "error", err)
			}
			return
		}
		if !st.UpdateAvailable {
			return
		}
		u.log.Info("a new game data release is available", "installed", st.InstalledVersion, "latest", st.LatestVersion)
		if u.opts.AutoUpdate {
			if err := u.startUpdate("", src); err != nil && !errors.Is(err, ErrBusy) {
				u.log.Error("cannot start the update", "error", err)
			}
		}
	}

	cycle()
	ticker := time.NewTicker(u.opts.CheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cycle()
		}
	}
}

func percent(done, total int64) int {
	if total <= 0 {
		return 0
	}
	p := int(done * 100 / total)
	if p > 100 {
		p = 100
	}
	return p
}
