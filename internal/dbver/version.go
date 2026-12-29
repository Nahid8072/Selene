package dbver

import "fmt"

// ExpectedMajor is the only PostgreSQL major version Selene accepts.
const ExpectedMajor = 16

// Major returns the PostgreSQL major from server_version_num.
// PostgreSQL 10 and later encode that value as major*10000 + minor.
func Major(versionNum int) int {
	return versionNum / 10000
}

// Accept reports whether versionNum is PostgreSQL 16.
func Accept(versionNum int) error {
	major := Major(versionNum)
	if major != ExpectedMajor {
		return fmt.Errorf("postgresql major version %d is refused", major)
	}
	return nil
}
