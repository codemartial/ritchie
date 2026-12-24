# Ritchie

Ritchie is a programming language for distributed business applications. It
targets an abstract machine that models a distributed system rather than a
single computer. Thus Ritchie programs are decomposable at deployment time,
whether they are deployed as one monolithic process or distributed across a
cluster.

## Goals

- An abstract machine for standardising distributed system components and their interactions ([RITE](docs/rite.md))
- A programming language that enforces the said programming model
- 
- An executable representation for distributed application architecture
- Clean separation of functional, non-functional and operational concerns

## The Project

The abstract machine, [RITE](docs/rite.md) (Reliable Interaction with Typed
Endpoints), incorporates the conceptual building blocks of distributed systems,
such as stateless services, transactional state, query views, event streams and
a service mesh. It also defines interaction modes between these components
following established reliability patterns.

Ritchie gives the syntactic form to RITE's concepts. Its compiler provides the
enforcement of the RITE model and ensures that even in a monolithic form, the
components are distinct and ready for deployment into a distributed topology.
The compiler lowers each program to a small kernel language and generates Go,
which it builds into a native executable.

## Features

Ritchie is designed to be a productive general-purpose programming language
for business applications. Its features include

- fully managed memory model with value semantics for local types
- archetypes for remote services, persistent data, queries and event streams
- a novel error handling model that combines the structural convenience of exceptions with predictable control flow of inline errors
- dual-class error handling, with clean separation between domain errors and runtime errors
- built-in types for decimal numbers, civil dates and times, timestamps, and durations
- automatic concurrency with eager dispatch and mutation-aware dataflow scheduling of remote operations

## Status

Ritchie is in active, early-stage development. The complete, proposed feature
set is as documented in the [reference](docs/ritchie-reference/). The
implemented feature set is as documented in the [skill](skill/SKILL.md). Ritchie
programs currently compile into a modular monolith.

This repository holds the [compiler](src/), the [language
reference](docs/ritchie-reference/), the [RITE document](docs/rite.md),
and an [agent skill](skill/SKILL.md) for writing Ritchie.

## A first program

```ritchie
$User {
    unique String name
}

$User.name() -> String {
    return self.name
}

@Greeter { }

@Greeter.sayHello(String toWhom) -> String {
    $User u = $User[name: toWhom]
        else create $User{} then {
            return f"Hello new user {u.name()}"
        }
    return f"Hello registered user {u.name()}"
}
```

| SOURCE FORM	| MEANING |
|-------------|---------|
|`$User`	|Persistent state with durable identity.|
|`$User.name()` | Behaviour that owns access to entity state.|
|`else create`	|Atomic get-or-create.|
|`@Greeter`	|A stateless networked application boundary.|
|`@Greeter.sayHello()`|	An API endpoint of the Greeter service.|

```

## Building and running

Building the Ritchie compiler needs Go 1.27. The installation holds the
compiled language runtime and the Go tools that build a program, so
`ritchie compile` and `ritchie run` do not need Go. The executable that
`ritchie compile` creates is a normal binary.

```sh
go -C src test ./...
go -C src run ./cmd/ritchie-build --prefix "$HOME/.local"
rcrun program.ri
```

`ritchie-build` installs the `ritchie` command, with the subcommands
`compile`, `run`, and `kernel print`, in `bin/` under the prefix, and the
compiled runtime in `lib/ritchie/`. The directory `bin/` must be on the
`PATH`. The scripts `rcc` and `rcrun` beside `ritchie` run `ritchie compile`
and `ritchie run`. `rcrun -` reads one source file from standard input, and
`rcrun --help` lists the options. `print` writes to standard output,
and `log` and error reports write to standard error.

## Documents

| Path | Contents |
|---|---|
| [`docs/ritchie-reference.pdf`](docs/ritchie-reference.pdf) | The Ritchie language reference |
| [`docs/ritchie-reference/`](docs/ritchie-reference/) | The Typst sources of the reference |
| [`docs/rite.md`](docs/rite.md) | RITE, the execution model: endpoints, invocation, outcomes, deadlines, and state ownership |
| [`skill/SKILL.md`](skill/SKILL.md) | The agent skill, with a compact guide to the language as this compiler accepts it, whose examples compile and run |
| [`src/doc.go`](src/doc.go) | The command reference, also shown by `go doc ./src` |

`typst compile --root docs docs/ritchie-reference/main.typ ritchie-reference.pdf`
renders the reference from its sources.

## Licence

The compiler is licensed under the [Functional Source License, Version
1.1, ALv2 Future License](LICENSE), and each release becomes available
under the Apache License, Version 2.0, two years after its publication.
