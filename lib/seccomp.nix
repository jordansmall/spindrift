# Compiles a syscall denylist into the raw BPF filter bwrap's `--seccomp FD`
# reads. A denylist, not an allowlist: nobody can enumerate every syscall a
# Driver or Consumer build might need, and a denylist cannot break a working
# Box. clone/unshare/setns/personality are left out: denying only their
# namespace-creating uses needs argument-aware BPF rules.
{ pkgs }:
let
  # A denied syscall's compat-only alias (umount, clock_*64) must be listed too,
  # or compat processes reach it unfiltered (issue #6139).
  deniedSyscalls = [
    "acct"
    "add_key"
    "bpf"
    "clock_adjtime"
    "clock_adjtime64"
    "clock_settime"
    "clock_settime64"
    "create_module"
    "delete_module"
    "finit_module"
    "fsconfig"
    "fsmount"
    "fsopen"
    "fspick"
    "get_kernel_syms"
    "init_module"
    "ioperm"
    "iopl"
    "kexec_file_load"
    "kexec_load"
    "keyctl"
    "lookup_dcookie"
    "mount"
    "mount_setattr"
    "move_mount"
    "nfsservctl"
    "open_by_handle_at"
    "open_tree"
    "perf_event_open"
    "pivot_root"
    "process_vm_readv"
    "process_vm_writev"
    "ptrace"
    "query_module"
    "reboot"
    "request_key"
    "settimeofday"
    "stime"
    "swapoff"
    "swapon"
    "syslog"
    "umount"
    "umount2"
    "ustat"
    "vm86"
    "vm86old"
  ];

  denylistCArray = builtins.concatStringsSep ", " (map (name: ''"${name}"'') deniedSyscalls);

  generatorSrc = pkgs.writeText "spindrift-seccomp-gen.c" ''
    #include <errno.h>
    #include <fcntl.h>
    #include <seccomp.h>
    #include <stdint.h>
    #include <stdio.h>
    #include <stdlib.h>
    #include <unistd.h>

    static const char *const denylist[] = { ${denylistCArray} };

    int main(int argc, char **argv) {
      if (argc != 2) {
        fprintf(stderr, "usage: %s <output-path>\n", argv[0]);
        return 1;
      }

      scmp_filter_ctx ctx = seccomp_init(SCMP_ACT_ALLOW);
      if (ctx == NULL) {
        fprintf(stderr, "seccomp_init failed\n");
        return 1;
      }

      /* Default BADARCH is KILL, so without compat arches every i386/x32 or
         AArch32 process dies on its first syscall (issue #6139). Do not set
         BADARCH to ALLOW: that would let those syscalls bypass the denylist. */
      static const struct { uint32_t arch; const char *name; } compat[] = {
    #if defined(__x86_64__)
        { SCMP_ARCH_X86, "x86" }, { SCMP_ARCH_X32, "x32" },
    #elif defined(__aarch64__)
        { SCMP_ARCH_ARM, "arm" },
    #endif
        { 0, NULL }
      };
      for (size_t i = 0; compat[i].name != NULL; i++) {
        int arc = seccomp_arch_add(ctx, compat[i].arch);
        if (arc != 0) {
          fprintf(stderr, "seccomp_arch_add(%s) failed: %d\n", compat[i].name, arc);
          exit(1);
        }
      }

      size_t n = sizeof(denylist) / sizeof(denylist[0]);
      for (size_t i = 0; i < n; i++) {
        int sysno = seccomp_syscall_resolve_name(denylist[i]);
        if (sysno == __NR_SCMP_ERROR) {
          /* Unknown to libseccomp. A name missing only on the native arch
             resolves to a pseudo-number and still filters the compat arches. */
          continue;
        }
        int rc = seccomp_rule_add(ctx, SCMP_ACT_ERRNO(EPERM), sysno, 0);
        if (rc != 0) {
          fprintf(stderr, "seccomp_rule_add(%s) failed: %d\n", denylist[i], rc);
          exit(1);
        }
      }

      int fd = open(argv[1], O_WRONLY | O_CREAT | O_TRUNC, 0644);
      if (fd < 0) {
        fprintf(stderr, "open(%s) failed\n", argv[1]);
        return 1;
      }

      int rc = seccomp_export_bpf(ctx, fd);
      if (rc != 0) {
        fprintf(stderr, "seccomp_export_bpf failed: %d\n", rc);
        return 1;
      }

      close(fd);
      seccomp_release(ctx);
      return 0;
    }
  '';
in
pkgs.stdenv.mkDerivation {
  name = "spindrift-syscall-filter.bpf";
  dontUnpack = true;
  buildInputs = [ pkgs.libseccomp ];
  buildPhase = ''
    $CC -O2 -Wall -Wextra -o gen ${generatorSrc} -lseccomp
    ./gen filter.bpf
  '';
  installPhase = ''
    cp filter.bpf $out
  '';
}
