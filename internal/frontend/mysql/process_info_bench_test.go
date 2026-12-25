package mysql

import "testing"

// BenchmarkFindPIDBySocketInodeMiss measures the worst-case /proc fd scan
// used for local client attribution when the requested inode is not present.
func BenchmarkFindPIDBySocketInodeMiss(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_ = findPIDBySocketInode("18446744073709551615")
	}
}
