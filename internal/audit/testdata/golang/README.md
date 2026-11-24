# Go module fixture

`fixture/` is a synthetic Go module written for AISAI's tests. It has no
third-party code and no dependencies.

Licence: MIT, the same as the repository (`LICENSE` at the root).

The tests zip it at run time under `example.com/fixture@v1.0.0/`, the layout of
a module proxy archive, so no binary archive is stored here.
