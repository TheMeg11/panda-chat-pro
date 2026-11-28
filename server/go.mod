module pandachat

go 1.24

require (
	github.com/gorilla/websocket v1.5.3
	github.com/mattn/go-sqlite3 v1.14.53
	golang.org/x/crypto v0.31.0
	golang.org/x/image v0.23.0
	golang.org/x/text v0.21.0
)

// The upstream vanity hosts (go.googlesource.com) are mirrored on GitHub;
// pinning the mirrors keeps builds working behind restrictive egress.
replace (
	golang.org/x/crypto => github.com/golang/crypto v0.31.0
	golang.org/x/image => github.com/golang/image v0.23.0
	golang.org/x/text => github.com/golang/text v0.21.0
)
