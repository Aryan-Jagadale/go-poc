# When NOT to use an interface, plus `any`, type switches and embedding

A note to come back to. The examples use other domains (shapes, loggers,
HTTP) on purpose, so the drill is still yours to solve.

---

## 1. Interfaces have a cost

TS/NestJS and Java habits say "always code to an interface." In Go, every
interface costs something:

| Cost | What it feels like |
|---|---|
| **Indirection** | "Go to definition" lands on the interface, not the code. You hunt for the real implementation. |
| **Two places to change** | Add a method and you edit the interface **and** the struct, every time. |
| **Hidden methods** | A constructor that returns an interface hides every method not in it. |
| **No real benefit** | With one implementation and nothing to fake, there's nothing to swap. |

> **Rule:** start with a concrete type. Add an interface only when a real
> need shows up. Go makes that cheap, because satisfaction is implicit, so
> you can add the interface later without touching the struct.

---

## 2. The 3-question test (from Drill 1)

Create an interface only if **at least one** is true:

1. **Two or more real implementations** exist, or definitely will (Email
   and SMS, two bank providers).
2. **A boundary you need to fake:** network, database, clock, file system,
   third-party SDK.
3. **The consumer needs a small subset** of a big type's methods
   (consumer-side interface, Drill 4).

If all three answers are "no", **use the concrete type.**

---

## 3. A catalogue of smells

| Smell | Example | Why it's a smell | Fix |
|---|---|---|---|
| **`I` prefix / `Impl` suffix** | `IShape` + `shapeImpl` | A habit from C#/Java/TS. In Go it usually means one interface, one struct, for no reason. | Delete the interface; name the struct `Shape`. |
| **Constructor returns an interface** | `func NewLogger() ILogger` | Callers lose every method not listed, and you can't add methods without breaking other implementations. | **Return the concrete type**: `func NewLogger() *Logger`. |
| **Interface around a value type** | `IPoint{ X(); Y(); Add(IPoint) }` | Plain data with no behaviour to swap. Every `Add` now allocates and dispatches dynamically. | A plain struct: `type Point struct{ X, Y int }`. |
| **Single-implementation pure logic** | `IFormatter` with one `formatterImpl` | Pure, in-process, deterministic. You can test it directly. | A plain **function**: `func format(...)`. |
| **Giant provider-side interface** | `Store` with 10 methods, consumer uses 2 | Every fake must implement all 10; the consumer depends on things it never calls. | A **consumer-side** 2-method interface (Drill 4). Keep the concrete store. |
| **"For mocking"** on something pure | `IMath` so tests can mock `Add` | Mocking pure logic tests the mock, not your code. | Test the real thing. |

**Not a smell:** an interface with two real implementations that crosses an
I/O boundary. **Keep those.** A good refactor removes the needless ones and
**keeps the useful ones**, and can say why for each.

---

## 4. Refactoring recipe

1. **List every interface.** For each, count real implementations and find
   who consumes it.
2. **Apply the 3-question test.** Write one line of justification per
   interface, whether it's removed or kept.
3. **Single implementation and no fake needed:** delete the interface,
   rename `xImpl` to `X`, and have constructors **return `*X`**.
4. **Value type behind an interface:** replace it with a plain struct, or
   even a built-in type (`int64`).
5. **Single-method, single-implementation logic:** turn it into a function.
6. **Big interface, small consumer:** define a tiny interface **in the
   consumer**, accept it, and keep the concrete type for everyone else.
7. **Run the tests after each step.** Small, green steps.

---

## 5. `any`

- `any` is just another name for `interface{}`: the **empty interface**,
  with zero methods, so **every** type satisfies it.
- **The cost:** you throw away compile-time types. The compiler can't check
  what's inside; you find out at runtime.
- **Legitimate uses:**
  - Genuinely mixed data: decoded JSON, `fmt.Println(args ...any)`, an
    event log holding different event types.
  - Containers before generics existed. Today, prefer **generics**
    (`func Max[T cmp.Ordered](a, b T) T`) when the types are uniform.
- **Smell:** `map[string]any` for config, or `func Process(x any)` when only
  2 known types are ever passed. Use real types.

**TS contrast:** `any` in Go is closer to TS `unknown` than to TS `any`. You
**must** check the type before using it; there's no silent "trust me".

---

## 6. Type assertions and type switches

### Type assertion: one type
```go
s, ok := v.(string)       // comma-ok: ok=false if v isn't a string, no panic
s := v.(string)           // ⚠ panics if v isn't a string
w, ok := v.(io.Writer)    // works with interface types too: "does v have Write?"
```

### Type switch: many types
```go
switch x := v.(type) {
case nil:            // v is a nil interface
case int:            // x is an int here
case Circle:         // x is a Circle (value)
case *Circle:        // a DIFFERENT case: pointer vs value are different types
case fmt.Stringer:   // any type with String() string
default:             // x has v's type; %T prints its name
}
```

**Gotchas:**
- **Order matters.** Cases are checked top to bottom. If `Circle` also
  has a `String()` method and `fmt.Stringer` comes **first**, the Stringer
  case wins. Put **concrete types before interface types**.
- **`T` and `*T` are different types.** A `case Circle:` doesn't match a
  `*Circle`.
- **`case nil`** catches a nil interface (both slots empty, Drill 2).

### Closed set vs open set: type switch or interface method?

| | Type switch | Interface method |
|---|---|---|
| **Use when** | You own a **closed, known** set of types (your own event kinds) | **Others** will add new types later (plugins, new shapes) |
| **Adding a new type** | Edit the switch | Write a new type with the method; nobody else changes |
| **Logic lives** | In one central function | Spread across the types |

A type switch over types **you don't control** is a smell. Every new type
means editing your switch, the opposite of Drill 3's "add without
touching existing code."

---

## 7. Interface embedding: composing small interfaces

```go
type Reader interface { Read(p []byte) (int, error) }
type Writer interface { Write(p []byte) (int, error) }

type ReadWriter interface {   // embedding: "has both method sets"
	Reader
	Writer
}
```
- Build **big interfaces out of small ones**, not the other way round.
- **Accept the smallest one** a function needs. `io.Copy(dst Writer, src
  Reader)` doesn't ask for `ReadWriter`.
- A type satisfies `ReadWriter` automatically if it has both methods.

**Struct embedding is different:** `type Logger struct{ *bytes.Buffer }`
**promotes** the buffer's methods onto `Logger`. That's composition of
implementations, not interfaces. Useful, but don't confuse the two.

---

## 8. Concurrency doesn't care about interfaces

- Removing an interface doesn't remove the need for a **mutex**. If many
  goroutines touch a struct's fields, protect them either way.
- A struct with a mutex must **never be copied**, so use **pointer
  receivers** and return **`*T`** from the constructor. `go vet` flags
  copies (`copylocks`).
- **Immutable value types** (like a `Point` whose methods return new values)
  need **no lock**: nobody writes to them after creation, so sharing them is
  safe.
- Don't wrap a type in an interface "to make it thread-safe". Interfaces
  promise **methods**, never **safety**.

---

## 9. TS / NestJS vs Go

| TS / NestJS habit | Go habit |
|---|---|
| `interface IUserService` + `class UserService implements` | `type UserService struct`, with no interface until needed |
| Inject by interface token everywhere | Pass concrete types; accept small interfaces only at boundaries |
| Interfaces for DTOs and value objects | Plain structs |
| Mock everything in unit tests | Test real code; fake only I/O |
| `any` to silence the compiler | `any` only for truly mixed data; check the type before using it |

---

## 10. Interview answer templates

**"Why did you remove this interface?"**
> "It had one implementation, no I/O, and nothing to fake. The interface
> only added indirection and hid methods behind the constructor. Go lets me
> add an interface later without touching the struct, so I start concrete."

**"Why did you keep this one?"**
> "It has two real implementations and crosses an I/O boundary, so tests
> need a fake. It passes the 3-question test."

**"Type switch or interface method?"**
> "If the set of types is closed and mine, a type switch keeps the logic in
> one place. If other people will add types, an interface method lets them
> extend it without editing my code."

---

## 11. One-line summaries to memorise

1. **Start concrete.** Add an interface when a real need appears.
2. **Return structs**, accept (small) interfaces.
3. One implementation, no I/O, so no interface.
4. Value types are **structs**, not interfaces.
5. A one-method, one-implementation interface is often just a **function**.
6. `any` means "check the type before you use it."
7. In a type switch, put **concrete types before interface types**.
8. **Compose** big interfaces from small ones; **accept** the smallest.
9. Interfaces promise methods, never thread-safety.
