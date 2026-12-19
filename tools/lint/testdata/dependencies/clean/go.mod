module example.org/clean

go 1.26.0

// example.org/comment v1.0.0
require example.org/single v1.0.0

require (
	example.org/direct v1.2.3
	example.org/linked/v2 v2.0.0 // the reason for this version
)

require (
	example.org/indirect v0.0.0-20260101000000-abcdefabcdef // indirect
)

exclude (
	example.org/direct v1.2.2
)
