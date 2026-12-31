/*
 * Preloaded into the desktop's session. The container runtime of an older host
 * (libseccomp before it knew the call, as on RHEL 8) answers close_range with
 * EPERM. GLib falls back for ENOSYS only, so that no desktop program could
 * start another. This says what such a host means.
 */
#define _GNU_SOURCE
#include <errno.h>
#include <sys/syscall.h>
#include <unistd.h>

int close_range(unsigned int first, unsigned int last, int flags)
{
	int result = (int)syscall(SYS_close_range, first, last, flags);

	if (result < 0 && errno == EPERM)
		errno = ENOSYS;
	return result;
}
