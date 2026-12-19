module example.org/bad

go 1.26.0

require example.org/single v1.0.0

require (
	example.org/direct v1.2.3
	example.org/good v1.0.0
	example.org/nolicence v1.0.0
)

require example.org/indirect v0.1.0 // indirect
