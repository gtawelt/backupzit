package jobopts

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/max-zit/backupzit/internal/api"
	"github.com/max-zit/backupzit/internal/hypinv"
	"github.com/max-zit/backupzit/internal/imaging"
	"github.com/max-zit/backupzit/internal/repo"
)

// PVEStorageName is what Proxmox VE allows as the name of a storage.
var PVEStorageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)

// Options are optional settings of a job.
type Options struct {
	// LimitMBps limits the upload speed to the storage (MB/s; 0 = no
	// limit), between LimitFrom and LimitTo o'clock on the agent (equal:
	// all day).
	LimitMBps int `json:"limit_mbps,omitempty"`
	// FileReaders: how many files a files job reads at once (0.67, #88); 0:
	// automatic (archiver.FileReaders), 1: one after another.
	FileReaders int `json:"file_readers,omitempty"`
	LimitFrom   int `json:"limit_from,omitempty"`
	LimitTo     int `json:"limit_to,omitempty"`
	// PreCommand and PostCommand run on the agent before and after the
	// backup (sh -c on Linux, cmd /c on Windows), as the agent's account.
	PreCommand  string `json:"pre_command,omitempty"`
	PostCommand string `json:"post_command,omitempty"`
	// CommandMinutes is the time limit of each command (default 30).
	CommandMinutes int `json:"command_minutes,omitempty"`
	// ReplicaAgentID: Proxmox VM jobs keep replicas of their guests on the
	// node of this agent, on ReplicaStorage ("" = original storage).
	ReplicaAgentID int64  `json:"replica_agent,omitempty"`
	ReplicaStorage string `json:"replica_storage,omitempty"`
	// HVCluster: VM jobs of a Hyper-V failover cluster (members of a job for
	// the cluster) back up its clustered VMs on whichever node owns them, into
	// one repository of the cluster. Set when the job is created.
	HVCluster string `json:"hv_cluster,omitempty"`
	// AppConsistent: Hyper-V VM jobs back up a running VM only from an
	// application-consistent checkpoint (VSS in the guest); when that fails
	// the VM is skipped and the run fails, without a crash-consistent copy.
	AppConsistent bool `json:"app_consistent,omitempty"`
	// ExcludeDisks: Hyper-V and VMware (#152) VM jobs leave these disk
	// files out (name patterns such as *-data.vhdx or *_1.vmdk, or full
	// paths such as "[datastore1] sql/sql_1.vmdk").
	ExcludeDisks []string `json:"exclude_disks,omitempty"`
	// ImageExclude: All disks image jobs leave these disks out (#83), named
	// by serial number, model and size, never by number (agents 0.64 and
	// newer).
	ImageExclude []imaging.DiskKey `json:"image_exclude,omitempty"`
	// ImageDiskKey: the disk (and partitions) of an image job for one disk,
	// by serial number or partition table ID, never only by its number
	// (#113, 0.66). Jobs from before 0.66 get it from the disk their backups
	// show (imageDiskFromHistory) at their next run.
	ImageDiskKey *imaging.JobDisk `json:"image_disk_key,omitempty"`
	// CrashConsistentOK: Hyper-V VMs (names or patterns) that cannot prepare
	// a checkpoint themselves; a crash-consistent one is no warning for them.
	CrashConsistentOK []string `json:"crash_consistent_ok,omitempty"`
	// PVETempStorage: Proxmox VE storage for the temporary data while a
	// running VM on storage without snapshots is backed up (#221; "": chosen
	// by the agent).
	PVETempStorage string `json:"pve_temp_storage,omitempty"`
	// VMwareNoQuiesce: VMware VM jobs take their snapshots without VMware
	// Tools quiescing (crash-consistent), for guests whose quiescing fails
	// or misbehaves (#59). Off by default: application-consistent.
	VMwareNoQuiesce bool `json:"vmware_no_quiesce,omitempty"`
	// SQL Server jobs: the instance ("" = default), whether system
	// databases are included when all are backed up, and how often the
	// transaction logs are backed up (minutes, 0 = never).
	// SQLEngine is "postgres", "mysql" or "" for Microsoft SQL Server.
	SQLEngine     string `json:"sql_engine,omitempty"`
	SQLInstance   string `json:"sql_instance,omitempty"`
	SQLSystem     bool   `json:"sql_system,omitempty"`
	SQLLogMinutes int    `json:"sql_log_minutes,omitempty"`
	// NAS jobs: the share (smb://host/share or nfs://host/export) and the
	// account the agent connects with; the password is stored encrypted.
	NASURL      string `json:"nas_url,omitempty"`
	NASUser     string `json:"nas_user,omitempty"`
	NASDomain   string `json:"nas_domain,omitempty"`
	NASPassword string `json:"nas_password,omitempty"`
	// Microsoft 365 jobs: the app registration (directory and application
	// ID, client secret stored encrypted) and what is backed up.
	M365Tenant     string `json:"m365_tenant,omitempty"`
	M365Client     string `json:"m365_client,omitempty"`
	M365Secret     string `json:"m365_secret,omitempty"`
	M365NoMail     bool   `json:"m365_no_mail,omitempty"`
	M365NoOneDrive bool   `json:"m365_no_onedrive,omitempty"`
	// M365Calendar adds calendars and contacts; M365SharePoint the
	// document libraries of M365Sites (none: every site of the tenant).
	M365Calendar   bool     `json:"m365_calendar,omitempty"`
	M365SharePoint bool     `json:"m365_sharepoint,omitempty"`
	M365Sites      []string `json:"m365_sites,omitempty"`
	// M365ExcludeUsers and M365ExcludeSites are skipped when every account
	// or site is backed up (Paths or M365Sites empty).
	M365ExcludeUsers []string `json:"m365_exclude_users,omitempty"`
	M365ExcludeSites []string `json:"m365_exclude_sites,omitempty"`
	// M365ExcludeOneDrive are accounts whose OneDrive is left out while their
	// mail, calendars and contacts are backed up (#195; every account mode).
	M365ExcludeOneDrive []string `json:"m365_exclude_onedrive,omitempty"`
	// m365PickNone notes a form that chose "only these" without ticking any
	// account or site (not stored).
	M365PickNoneUsers bool `json:"-"`
	M365PickNoneSites bool `json:"-"`
	// Compression of new data: "" (default), "off", "fast" or "max".
	Compression string `json:"compression,omitempty"`
	// VMBlockSizeKiB is the block size of new VM disk images (0 = 1024).
	VMBlockSizeKiB int `json:"vm_block_size_kib,omitempty"`
	// DiskReaders: how many changed areas of a virtual disk a Hyper-V
	// backup reads at once; 0: automatic (repo.DefaultDiskReaders), 1: one
	// after another.
	DiskReaders int `json:"disk_readers,omitempty"`
	// VMBlocksCustom stays set once a size other than 1 MiB was chosen:
	// the repository may then hold such images, which agents without
	// configurable block sizes cannot use as a base, even after the job
	// returns to 1 MiB.
	VMBlocksCustom bool `json:"vm_blocks_custom,omitempty"`
	// MaxHours stops a backup or copy that runs longer (0 = no limit).
	MaxHours int `json:"max_hours,omitempty"`
	// RPOHours is the recovery point objective: the newest good backup
	// should not be older (0 = none).
	RPOHours int `json:"rpo_hours,omitempty"`
	// Window limits when scheduled and chained backups and copies may
	// start: from WindowFrom to WindowTo o'clock (console time; may span
	// midnight). Those that could not start in time are cancelled when it
	// closes. Restore tests and data checks are queued only while it is
	// open; SQL log backups and replicas ignore it (MED 9).
	Window     bool `json:"window,omitempty"`
	WindowFrom int  `json:"window_from,omitempty"`
	WindowTo   int  `json:"window_to,omitempty"`
	// CatchUp queues a backup that was cut off (the machine was shut down
	// or the agent stopped during it) once more, to start when the agent is
	// back, unless the next scheduled backup is within an hour (#91).
	CatchUp bool `json:"catch_up,omitempty"`
	// AttachReport attaches the report of each backup or copy run (PDF,
	// CSV and for VMs the CSV of the guests) to the run's email (#107).
	// Off by default.
	AttachReport bool `json:"attach_report,omitempty"`
	// BootChecks run inside the VMs of a Proxmox job's boot test (pve.Check,
	// one per line); BootOldest also boot-tests the oldest backup the job keeps
	// (0.61). Both only act when the boot test is on (Settings → Restore tests).
	BootChecks []string `json:"boot_checks,omitempty"`
	BootOldest bool     `json:"boot_oldest,omitempty"`
	// VSSMode: files jobs of Windows agents (#90). "" (Automatic) reads
	// from a VSS snapshot and falls back to reading without one with a
	// warning; api.VSSRequired fails the backup instead; api.VSSDisabled
	// reads without a snapshot and without a warning. Needs agent 0.64.
	VSSMode string `json:"vss_mode,omitempty"`
	// CopyAgentID: the agent that runs a copy job (#82); 0 is the agent of
	// the source job, as before 0.64. Another agent gets the source
	// storage's credentials and recovery key for each run.
	CopyAgentID int64 `json:"copy_agent,omitempty"`
}

func (o Options) Validate() error {
	if o.LimitMBps < 0 || o.LimitMBps > 100000 {
		return errors.New("the speed limit is between 1 and 100000 MB/s (0 for none)")
	}
	if o.LimitFrom < 0 || o.LimitFrom > 23 || o.LimitTo < 0 || o.LimitTo > 24 {
		return errors.New("the speed limit hours are between 0 and 24")
	}
	for _, c := range []string{o.PreCommand, o.PostCommand} {
		if len(c) > 4000 || strings.ContainsRune(c, 0) {
			return errors.New("commands have at most 4000 characters")
		}
	}
	switch o.SQLEngine {
	case "", "postgres", "mysql":
	default:
		return errors.New("unknown database engine")
	}
	if o.SQLEngine == "postgres" && o.SQLInstance != "" {
		if p, err := strconv.Atoi(o.SQLInstance); err != nil || p < 1 || p > 65535 {
			return errors.New("enter the PostgreSQL port, e.g. 5432 (empty: 5432)")
		}
	}
	if o.SQLLogMinutes != 0 && (o.SQLLogMinutes < 5 || o.SQLLogMinutes > 1440) {
		return errors.New("log backups run every 5 to 1440 minutes")
	}
	if len(o.SQLInstance) > 100 || strings.ContainsAny(o.SQLInstance, " \\/:;\"'\x00") {
		return errors.New("enter the instance name only, e.g. SQLEXPRESS (empty for the default instance)")
	}
	switch o.Compression {
	case repo.CompressionDefault, repo.CompressionOff, repo.CompressionFast, repo.CompressionMax:
	default:
		return errors.New("unknown compression level")
	}
	if err := repo.ValidateVMBlockSizeKiB(o.VMBlockSizeKiB); err != nil {
		return err
	}
	if err := repo.ValidateDiskReaders(o.DiskReaders); err != nil {
		return err
	}
	if len(o.ExcludeDisks) > 500 {
		return errors.New("list at most 500 disks to exclude")
	}
	for _, p := range o.ExcludeDisks {
		if len(p) > 1000 || strings.ContainsFunc(p, unicode.IsControl) {
			return fmt.Errorf("%q is not a disk file or pattern (one per line)", p)
		}
	}
	if o.PVETempStorage != "" && !PVEStorageName.MatchString(o.PVETempStorage) {
		return errors.New("the storage for temporary data must be the name of a Proxmox VE storage, e.g. local-lvm")
	}
	if len(o.CrashConsistentOK) > 200 {
		return errors.New("list at most 200 VMs that may be crash-consistent")
	}
	for _, p := range o.CrashConsistentOK {
		if _, err := path.Match(p, ""); err != nil || len(p) > 200 || strings.ContainsFunc(p, unicode.IsControl) {
			return fmt.Errorf("%q is not a VM name or pattern (one per line, * and ? allowed)", p)
		}
	}
	if o.Window && (o.WindowFrom < 0 || o.WindowFrom > 23 || o.WindowTo < 0 || o.WindowTo > 23 || o.WindowFrom == o.WindowTo) {
		return errors.New("the backup window needs a start and a different end hour")
	}
	if o.RPOHours < 0 || o.RPOHours > 8760 {
		return errors.New("the RPO is between 1 and 8760 hours (0 for none)")
	}
	if o.MaxHours < 0 || o.MaxHours > 720 {
		return errors.New("the time limit of a run is between 1 and 720 hours (0 for none)")
	}
	if o.CommandMinutes < 0 || o.CommandMinutes > 1440 {
		return errors.New("the command time limit is between 1 and 1440 minutes")
	}
	if _, err := hypinv.ParseChecks(o.BootChecks); err != nil {
		return err
	}
	if o.FileReaders < 0 || o.FileReaders > 16 {
		return errors.New("files read at once: 0 (automatic) to 16")
	}
	switch o.VSSMode {
	case "", api.VSSRequired, api.VSSDisabled:
	default:
		return errors.New("unknown VSS mode")
	}
	if len(o.ImageExclude) > MaxImageExclude {
		return fmt.Errorf("leave out at most %d disks", MaxImageExclude)
	}
	if k := o.ImageDiskKey; k != nil {
		if len(k.Model) > 200 || len(k.Serial) > 200 || len(k.GPTDiskID) > 64 || len(k.Partitions) > 256 || strings.ContainsFunc(k.Model+k.Serial+k.GPTDiskID, unicode.IsControl) || !k.Usable() {
			return errors.New("invalid disk of the image job")
		}
		for _, p := range k.Partitions {
			if len(p.GPTID) > 64 || strings.ContainsFunc(p.GPTID, unicode.IsControl) {
				return errors.New("invalid partition of the image job")
			}
		}
	}
	for _, k := range o.ImageExclude {
		if len(k.Model) > 200 || len(k.Serial) > 200 || len(k.GPTDiskID) > 64 || strings.ContainsFunc(k.Model+k.Serial+k.GPTDiskID, unicode.IsControl) {
			return errors.New("invalid disk to leave out")
		}
		if !k.Usable() {
			return errors.New("a disk to leave out needs a serial number or a disk ID (GPT disk GUID or MBR signature): without them it cannot be told apart from other disks")
		}
	}
	return nil
}

// MaxImageExclude bounds the disks a job leaves out.
const MaxImageExclude = 64

// HasCommands reports whether the job runs commands on the agent.
func (o Options) HasCommands() bool { return o.PreCommand != "" || o.PostCommand != "" }

// LimitText describes the speed limit for the job page.
func (o Options) LimitText() string {
	if o.LimitMBps == 0 {
		return "no limit"
	}
	s := fmt.Sprintf("%d MB/s", o.LimitMBps)
	if o.LimitFrom != o.LimitTo {
		s += fmt.Sprintf(" from %02d:00 to %02d:00, unlimited otherwise", o.LimitFrom, o.LimitTo)
	}
	return s
}

// apiOptions are the job options an agent needs for a run.
func (o Options) Apply(ar *api.Run, kind string) {
	if o.LimitMBps > 0 {
		ar.Limit = &api.SpeedLimit{BytesPerSec: int64(o.LimitMBps) << 20, FromHour: o.LimitFrom, ToHour: o.LimitTo}
	}
	ar.Repository.Compression = o.Compression
	if kind == api.KindBackup {
		ar.FileReaders = o.FileReaders
	}
	if kind == api.KindVMBackup {
		ar.Repository.VMBlockSizeKiB = o.VMBlockSizeKiB
		ar.Repository.DiskReaders = o.DiskReaders
		ar.Repository.NeedsVMBlocks = o.VMBlocksCustom || (o.VMBlockSizeKiB != 0 && o.VMBlockSizeKiB != 1024)
	}
	if kind != api.KindCopy && o.HasCommands() {
		min := o.CommandMinutes
		if min == 0 {
			min = 30
		}
		ar.PreCommand, ar.PostCommand, ar.CommandSeconds = o.PreCommand, o.PostCommand, min*60
	}
}

// inWindow reports whether hour h (0–23) lies in the job's backup window
// (always true without one).
func (o Options) InWindow(h int) bool {
	if !o.Window {
		return true
	}
	if o.WindowFrom < o.WindowTo {
		return h >= o.WindowFrom && h < o.WindowTo
	}
	return h >= o.WindowFrom || h < o.WindowTo
}

// WindowText is e.g. "22:00–06:00".
func (o Options) WindowText() string {
	return fmt.Sprintf("%02d:00–%02d:00", o.WindowFrom, o.WindowTo)
}
