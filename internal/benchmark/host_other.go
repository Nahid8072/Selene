//go:build !linux

package benchmark

func readHost(string) hostInfo {
	return hostInfo{}
}
