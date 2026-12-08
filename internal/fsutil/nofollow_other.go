//go:build !unix

package fsutil

// Windows has no O_NOFOLLOW; O_EXCL maps to CREATE_NEW, which already refuses an existing
// link.
const oNoFollow = 0
