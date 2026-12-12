module github.com/go-uesm/qspiflashvolume/examples/wio-terminal

go 1.24

require (
	tinygo.org/x/drivers v0.37.0
	tinygo.org/x/tinyfont v0.7.0
)

require (
	github.com/go-uesm/qspiflashvolume v0.0.0
	github.com/google/shlex v0.0.0-20191202100458-e7afc7fbc510 // indirect
)

replace github.com/go-uesm/qspiflashvolume => ../..
