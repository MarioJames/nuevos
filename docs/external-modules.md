# Modules outside this repository

A company can keep its own modules in a private repository and pack them
into Nuevos together with the modules of this repository. An extra module
is then a part of the program like any other: it is trusted code that runs
with the rights of the program, so pack only modules you would run without
asking. Plugins (see [plugins.md](plugins.md)) are for what people install
while the program runs; packing happens before, by the operator.

## Layout

Each extra module is one directory with the layout of `modules/<name>`; the
name of the directory is the name of the module.

```
acme/
  go.mod
  modules/
    hello/
      module.json
      hello.go          package hello, with Open
      internal/         optional
      ui/               optional
        ui.json
        Hello.tsx
        locales/
          zh-CN.json
          en-US.json
```

`module.json` is the manifest of `modules/<name>` (`requires`, `publishes`,
`receives`); `{}` is enough for a module that needs nothing. `hello.go` has
`package hello` and `Open(context.Context, module.Deps) (module.Parts,
error)`, as in [Add a module](../README.md#add-a-module). The Go code
imports `github.com/MarioJames/nuevos/module`,
`github.com/MarioJames/nuevos/server` and `github.com/MarioJames/nuevos/platform/...`
and its own `internal/` packages — never `.../modules/...`, not even its
own in this repository. The web interface is declared as for modules
here: `ui/ui.json` with `pages`, `slots`, `opens` and `entries`, and the
texts in `ui/locales/`. It imports `@nuevos/ui`, `@lobehub/ui`, `react`
and the other public packages; there needs to be no `node_modules` near
it, and the generated types in `ui/src/types.gen.ts` stay those of this
repository; a build with extra modules writes the types including them
to a temporary file for that build only.

The directory lies in a Go module of its own — a `go.mod` in it or above
it — that requires this repository and its `server` module:

```go
module example.com/acme

go 1.27

require github.com/MarioJames/nuevos v0.0.0

require github.com/MarioJames/nuevos/server v0.0.0
```

Nothing in that `go.mod` names a version of Nuevos to download for a pack
build: the build uses this checkout.

## Packing

```sh
go run ./cmd/pack -o dist -extra /path/to/acme/modules/hello,/path/to/acme/modules/billing
go run ./cmd/pack -o dist -extra /path/to/acme/modules/hello -modules access,hello
```

`-extra` names the directory of each extra module, comma-separated.
`-modules` and `-theme` work as they do without it, and the extra modules
are part of the build like the others: a settings section with their name
turns them on. `-extra` without `-o` is an error — the list in the
checkout (`cmd/nuevos/modules_gen.go`) never names a module from outside
this repository. For one build, `cmd/pack` writes that list with the
extra modules into a temporary overlay and a `go.work` that uses this
repository, its `server` module and the Go module of each extra module,
and replaces the versions of this repository (and of another extra
module) named in those `go.mod` files with the local directories;
nothing in the checkout or in the extra directories changes. When a
dependency of an extra module is not downloaded yet, `go build` says so.

## What is checked

Before anything is built, `cmd/pack` answers with an error when:

- a path in `-extra` is no directory, or has no `module.json` or no
  `<name>.go`;
- the name of a directory is already the name of a module in `modules/`
  or of another extra module;
- no `go.mod` is found in the directory or above it;
- a module `requires` a module that is not in this build, or `receives`
  a fact that no module in this build publishes — extra modules count
  like the others here.

The web interface is checked as for the modules of this repository: the
declarations in `ui/ui.json`, the views and slots they name, the texts in
`ui/locales/`, and that no module imports from another one.
