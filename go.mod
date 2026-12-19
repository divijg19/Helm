module github.com/divijg19/Helm

go 1.27.0

require golang.org/x/mod v0.41.0

// v1+ was superseded by the v0.3.0 line. The module proxy retains cached
// versions, so they are retracted rather than assumed deleted.
retract [v1.0.0, v1.9.10]
