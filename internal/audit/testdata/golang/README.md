# Go module fixture

`fixture/` is a synthetic Go module written for AISAI's tests. It has no
third-party code and no dependencies.

Licence: MIT, the same as the repository (`LICENSE` at the root).

The tests zip it at run time under `example.com/fixture@v1.0.0/`, the layout of
a module proxy archive.

`go-homedir-v1.1.0.zip` is the Go proxy archive for
`github.com/mitchellh/go-homedir@v1.1.0`. It includes the upstream MIT licence
and copyright notice. `TestGoAuditWithPublishedModuleFixture` replays the archive
and its public Go checksum so the acquisition and scan can run without network
access. Its advisory record is synthetic.
