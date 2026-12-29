// SPDX-License-Identifier: GPL-2.0-only

// Package sandbox confines the skvmd web service: it drops root for a
// dedicated user, sets no-new-privs, restricts the file system with
// Landlock, and blocks system calls the service never needs with seccomp.
package sandbox

import (
	"bufio"
	"debug/elf"
	"errors"
	"fmt"
	"os"
	"os/user"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Lookup returns a user's uid and primary gid.
func Lookup(name string) (uid, gid int, err error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("user %s: bad ids", name)
	}
	return uid, gid, nil
}

// DropTo switches every thread to the user (with its supplementary groups
// from /etc/group) and verifies root cannot be regained.
func DropTo(name string) error {
	u, err := user.Lookup(name)
	if err != nil {
		return err
	}
	uid, gid, err := Lookup(name)
	if err != nil {
		return err
	}
	gids := []int{gid}
	if ids, err := u.GroupIds(); err == nil {
		for _, s := range ids {
			if g, err := strconv.Atoi(s); err == nil && g != gid && g != 0 {
				gids = append(gids, g)
			}
		}
	}
	// Go applies these to all threads (since Go 1.16).
	if err := syscall.Setgroups(gids); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setresgid(gid, gid, gid); err != nil {
		return fmt.Errorf("setresgid: %w", err)
	}
	if err := syscall.Setresuid(uid, uid, uid); err != nil {
		return fmt.Errorf("setresuid: %w", err)
	}
	if syscall.Setuid(0) == nil || os.Geteuid() == 0 {
		return errors.New("still able to become root after dropping privileges")
	}
	return nil
}

// NoNewPrivs stops this process and its children from gaining privileges.
func NoNewPrivs() error {
	return unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
}

// Rule grants access beneath a path.
type Rule struct {
	Path  string
	Write bool // read-only otherwise
	Exec  bool // may be executed (Enter grants this to the program itself)
}

const (
	fsRead  = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsWrite = unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_DIR
	// Rights handled (denied unless a rule grants them). Never granted:
	// MAKE_CHAR/BLOCK/FIFO/SOCK/SYM; EXECUTE only to the program itself and
	// its loader, for Enter's re-exec (seccomp then blocks execve).
	fsHandledV1 = fsRead | fsWrite | unix.LANDLOCK_ACCESS_FS_EXECUTE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_SOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	fsRefer = unix.LANDLOCK_ACCESS_FS_REFER // ABI 2: rename/link across directories
)

// Landlock restricts file access to the rules. Paths that do not exist are
// skipped. It needs no-new-privs (or CAP_SYS_ADMIN) first.
func Landlock(rules []Rule) error {
	abi, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if e != 0 {
		return fmt.Errorf("landlock not available: %w", e)
	}
	handled := uint64(fsHandledV1)
	write := uint64(fsWrite)
	if abi >= 2 {
		handled |= fsRefer
		write |= fsRefer
	}
	// Only handled_access_fs (the ABI 1-3 layout); later fields stay unset.
	attr := unix.LandlockRulesetAttr{Handled_access_fs: handled}
	fd, _, e := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr.Handled_access_fs), 0)
	if e != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", e)
	}
	defer unix.Close(int(fd))
	for _, r := range rules {
		f, err := os.OpenFile(r.Path, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			continue
		}
		access := uint64(fsRead)
		if r.Write {
			access |= write
		}
		if r.Exec {
			access |= unix.LANDLOCK_ACCESS_FS_EXECUTE
		}
		if st, err := f.Stat(); err == nil && !st.IsDir() {
			// Rules on files may only carry file rights.
			access &= unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE |
				unix.LANDLOCK_ACCESS_FS_EXECUTE
		}
		pb := unix.LandlockPathBeneathAttr{Allowed_access: access, Parent_fd: int32(f.Fd())}
		_, _, e := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, unix.LANDLOCK_RULE_PATH_BENEATH,
			uintptr(unsafe.Pointer(&pb)), 0, 0, 0)
		f.Close()
		if e != 0 {
			return fmt.Errorf("landlock_add_rule %s: %w", r.Path, e)
		}
	}
	if _, _, e := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0); e != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", e)
	}
	return nil
}

// enteredEnv marks the program Enter re-executed. It is only a hint:
// the re-executed program checks that the restrictions are in place.
const enteredEnv = "SKVMD_SANDBOX_ENTERED"

// Enter applies no-new-privs and the Landlock rules to the whole process.
// Both act on the calling thread only, and a Go program already runs on
// several threads when main starts, so applying them in place would leave
// the other threads unrestricted (and could fail outright when the
// goroutine moved threads between the two calls). Enter applies them to one
// locked thread and re-executes the program from it: the new program starts
// with that single thread, and every thread it creates inherits both. In
// the re-executed program, Enter checks that they hold and returns; it
// returns only there, or with an error.
func Enter(rules []Rule) error {
	if os.Getenv(enteredEnv) == "1" {
		os.Unsetenv(enteredEnv)
		return checkEntered()
	}
	runtime.LockOSThread() // never unlocked: this thread execs or the program exits
	if err := NoNewPrivs(); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	rules = append(rules, Rule{Path: exe, Exec: true})
	interp, err := interpreter(exe)
	if err != nil {
		return err
	}
	if interp != "" {
		rules = append(rules, Rule{Path: interp, Exec: true})
	}
	if err := Landlock(rules); err != nil {
		return err
	}
	env := append(os.Environ(), enteredEnv+"=1")
	return fmt.Errorf("re-executing %s: %w", exe, syscall.Exec(exe, os.Args, env))
}

// checkEntered confirms the process runs with no-new-privs and under
// Landlock: /usr/bin is never in the rules, so it must not be readable.
func checkEntered() error {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return err
	}
	defer f.Close()
	nnp := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "NoNewPrivs:"); ok {
			nnp = strings.TrimSpace(v) == "1"
		}
	}
	if !nnp {
		return errors.New("sandbox: no-new-privs is not set after re-exec")
	}
	if d, err := os.Open("/usr/bin"); err == nil {
		d.Close()
		return errors.New("sandbox: Landlock is not in effect after re-exec")
	} else if !errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("sandbox: checking Landlock: %w", err)
	}
	return nil
}

// interpreter returns the dynamic loader named in an ELF program (empty
// for a static one); exec needs execute rights on it too.
func interpreter(exe string) (string, error) {
	f, err := elf.Open(exe)
	if err != nil {
		return "", err
	}
	defer f.Close()
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			b := make([]byte, p.Filesz)
			if _, err := p.ReadAt(b, 0); err != nil {
				return "", err
			}
			return strings.TrimRight(string(b), "\x00"), nil
		}
	}
	return "", nil
}

// Denied lists system calls the web service never makes; they fail with
// EPERM. (A deny list: the Go runtime's own needs change between releases.)
var Denied = append([]uintptr{
	unix.SYS_EXECVE, unix.SYS_EXECVEAT, // nothing to run once split from privd
	unix.SYS_PTRACE, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT, unix.SYS_CHROOT,
	unix.SYS_MOVE_MOUNT, unix.SYS_FSOPEN, unix.SYS_FSMOUNT, unix.SYS_FSCONFIG,
	unix.SYS_FSPICK, unix.SYS_OPEN_TREE, unix.SYS_OPEN_TREE_ATTR, unix.SYS_MOUNT_SETATTR,
	unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_KEXEC_LOAD, unix.SYS_KEXEC_FILE_LOAD,
	unix.SYS_INIT_MODULE, unix.SYS_FINIT_MODULE, unix.SYS_DELETE_MODULE,
	unix.SYS_BPF, unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD,
	unix.SYS_KEYCTL, unix.SYS_ADD_KEY, unix.SYS_REQUEST_KEY,
	unix.SYS_REBOOT, unix.SYS_SWAPON, unix.SYS_SWAPOFF, unix.SYS_ACCT,
	unix.SYS_SETTIMEOFDAY, unix.SYS_CLOCK_SETTIME, unix.SYS_CLOCK_ADJTIME, unix.SYS_ADJTIMEX,
	unix.SYS_SETHOSTNAME, unix.SYS_SETDOMAINNAME, unix.SYS_SYSLOG,
	unix.SYS_OPEN_BY_HANDLE_AT, unix.SYS_NAME_TO_HANDLE_AT, unix.SYS_QUOTACTL,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_VHANGUP, unix.SYS_PIDFD_GETFD,
	unix.SYS_SETUID, unix.SYS_SETGID, unix.SYS_SETREUID, unix.SYS_SETREGID,
	unix.SYS_SETRESUID, unix.SYS_SETRESGID, unix.SYS_SETFSUID, unix.SYS_SETFSGID,
	unix.SYS_SETGROUPS, unix.SYS_CAPSET,
}, deniedArch...)

// Seccomp installs the deny-list filter on every thread (needs no-new-privs).
func Seccomp(denied []uintptr) error {
	const (
		ldAbsW  = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jeqK    = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		retK    = unix.BPF_RET | unix.BPF_K
		offNr   = 0 // struct seccomp_data: nr, arch, ...
		offArch = 4
	)
	prog := []unix.SockFilter{
		{Code: ldAbsW, K: offArch},
		{Code: jeqK, Jt: 1, Jf: 0, K: auditArch},
		{Code: retK, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: ldAbsW, K: offNr},
	}
	for _, nr := range denied {
		prog = append(prog,
			unix.SockFilter{Code: jeqK, Jt: 0, Jf: 1, K: uint32(nr)},
			unix.SockFilter{Code: retK, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)})
	}
	prog = append(prog, unix.SockFilter{Code: retK, K: unix.SECCOMP_RET_ALLOW})
	fprog := unix.SockFprog{Len: uint16(len(prog)), Filter: &prog[0]}
	_, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER,
		unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&fprog)))
	if e != 0 {
		return fmt.Errorf("seccomp: %w", e)
	}
	return nil
}
