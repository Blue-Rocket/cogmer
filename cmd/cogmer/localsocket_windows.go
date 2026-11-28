package main

import "os"

// fileOwner cannot name a file's owner from its mode bits on Windows, so the socket is
// refused there (D-325, a hosted daemon serves its page on a Unix socket).
func fileOwner(os.FileInfo) (int, bool) { return 0, false }
