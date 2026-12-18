package atomicfile

// syncDir does nothing on Windows, and opens nothing, because there is nothing
// it could do. os.File.Sync is syscall.Fsync, which on Windows is
// FlushFileBuffers, and FlushFileBuffers fails on a directory handle — so the
// !windows implementation would not merely be useless here, it would return an
// error from every call. Publish calls syncDir after every link and Replace
// after every rename, so that is every artifact cappy writes.
//
// The cost is real and is not worked around: a directory entry created here is
// durable when the filesystem decides it is, so a crash between the link and
// the entry reaching disk can lose the name while keeping the bytes. Windows
// offers no supported call that closes that window, and the alternative —
// failing every write — loses the name and the bytes.
func syncDir(string) error { return nil }
