# Consumer-side interfaces, fakes, and concurrency

A note to come back to. The examples use a different domain (reports and
cloud storage) on purpose, so the drill is still yours to solve.

---

## 1. The big idea in one picture

```
  TypeScript / NestJS habit             Go habit
  ─────────────────────────             ────────
  storage module                        storage package
    interface IStorageService  ◄─┐        type Client struct   (6 methods)
    class StorageService         │
      implements IStorageService │      reports package  (the CONSUMER)
                                 │        type FileSaver interface {
  reports module                 │            Save(...)          ← only what I call
    constructor(                 │        }
      @Inject(STORAGE)           │        type Reporter struct { saver FileSaver }
      s: IStorageService) ───────┘
```

- **TS:** the **provider** declares the interface and the class says
  `implements`. Every consumer depends on the provider's full interface.
- **Go:** the **consumer** declares a tiny interface listing only the methods
  **it** calls. The provider never knows the interface exists, and it fits
  automatically (implicit satisfaction, Drill 1).

> **Rule:** define an interface where it is **used**, not where it is
> implemented.

---

## 2. Why consumer-side? Four concrete reasons

| Reason | What it means in practice |
|---|---|
| **Small** | The storage client has 6 methods; the reporter calls 1. A 1-method interface is all the reporter needs to depend on. |
| **Easy to fake** | A fake for a 1-method interface is about 10 lines. A fake for 6 methods means 5 empty stubs nobody uses. |
| **No import cycle** | The provider package never imports the consumer's interface, so dependencies only point one way. |
| **Provider can grow freely** | The storage team adds `Copy()` tomorrow. The reporter's interface doesn't change, nothing breaks, and nothing needs recompiling. |

**Interface Segregation Principle, the Go way:** many tiny interfaces, each
owned by the package that needs it.

---

## 3. "Accept interfaces, return structs"

```go
// Provider: RETURN a concrete struct.
func NewClient(url string) *Client      // callers get every method

// Consumer: ACCEPT an interface.
func NewReporter(s FileSaver) *Reporter // any Save-capable thing fits
```

**Why return a struct:** the caller gets the full type and can use any method.
The provider can add methods without breaking anyone. If it returned an
interface, adding a method to that interface would break every other
implementation.

**Why accept an interface:** it's the narrowest promise the function needs,
so you can pass the real client in `main` and a fake in tests.

**TS contrast:** NestJS often returns interfaces from factories and injects
by token. In Go there's no DI container. `main` just calls constructors and
passes values in.

---

## 4. The composition root

```
main.go        →  NewReporter(storage.NewClient("s3://..."))   real
reporter_test  →  NewReporter(&fakeSaver{...})                fake
```

- `main` is the **only** place that knows about the real implementation.
- The consumer (`Reporter`) never imports a concrete client type. It only
  knows its own interface.
- If your consumer's struct field is `*storage.Client`, it's welded to the
  real thing and you can't test it without the network.

---

## 5. Compile-time checks: proving the real thing still fits

```go
// in the CONSUMER package (or main):
var _ FileSaver = (*storage.Client)(nil)
```

- This costs nothing at runtime. If the storage team renames `Save`, **your
  build** fails immediately, not a test three weeks later.
- Read it as: "a nil `*storage.Client`, put into a `FileSaver` box, must
  compile."
- The pointer form `(*T)(nil)` matters when methods have pointer receivers
  (Drill 1 and Drill 3).

---

## 6. Fakes, not mocks

| | Fake (Go style) | Mock library (common in TS/Jest) |
|---|---|---|
| What it is | A small, real, working implementation with scripted behaviour | Generated object recording "expect X to be called with Y" |
| Tests check | **Outcomes**: the result, the error, the state | **Interactions**: which calls happened, in what order |
| Breaks when | Behaviour really changes | You refactor internals, even if behaviour is the same |

A good fake:
1. **Is scriptable:** "fail twice, then succeed", "hang until cancelled".
2. **Records what it saw:** call count and requests, so tests can assert on
   retries and idempotency keys.
3. **Behaves like the real thing on the edges:** it **honours `ctx`**. If the
   real client would stop on cancellation, the fake must too, or your
   timeout tests hang.
4. **Is goroutine-safe** if the code under test is concurrent (section 8).

Counting calls is fine when the call count **is** the behaviour, for example
"don't retry a declined card" or "charge at most once".

---

## 7. Errors across the boundary

- The provider exports **sentinels** (`storage.ErrNotFound`,
  `storage.ErrThrottled`). The consumer checks them with `errors.Is` (Drill 2).
- **The consumer decides what is retryable.** The provider only describes
  what happened. "Throttled means retry" is the reporter's policy, so it
  belongs in the reporter.
- A call that hit its deadline returns `context.DeadlineExceeded`. Treat it
  like any other error: classify it, wrap it with `%w`, never compare strings.
- When you wrap (`fmt.Errorf("upload %s attempt %d: %w", id, n, err)`), the
  caller can still do `errors.Is(err, storage.ErrThrottled)`.

---

## 8. Concurrency and interfaces (interviewers love this)

### 8.1 An interface says nothing about thread-safety
`type FileSaver interface { Save(...) error }` doesn't tell you whether
`Save` can be called from 50 goroutines at once.
- **Write the contract down** in the doc comment: "Implementations must be
  safe for concurrent use."
- **Every** implementation must honour it, **including your fake.** A fake
  with an unprotected `calls++` will fail `go test -race`, even if your
  production code is perfect.

### 8.2 A mutex inside means a pointer receiver
```go
type fakeSaver struct {
    mu    sync.Mutex
    calls int
}
func (f *fakeSaver) Save(...) error { f.mu.Lock(); defer f.mu.Unlock(); f.calls++; ... }
```
- With a **value receiver**, every call would lock a **copy** of the mutex,
  so it would protect nothing. `go vet` reports this as `copylocks`.
- This is the receiver rule from Drill 3: **mutates, or holds a mutex, so
  use a pointer.**

### 8.3 `ctx` flows through the interface
- Any method that does I/O takes `ctx context.Context` **first**.
- A **per-call deadline** wraps the parent: `context.WithTimeout(parent, d)`.
  The child dies at whichever comes first, its own deadline or the parent's.
- **Always `cancel()`** the child after the call returns, or you leak timers.
- Before retrying, check whether **the caller** gave up (`parent.Err() != nil`).
  If so, stop; don't retry.

### 8.4 Shared state in the consumer needs a lock, and watch check-then-act
```go
// ❌ RACE: two goroutines both see "not done", both upload
if !r.done[id] {        // check
    r.upload(id)        // act
    r.done[id] = true
}
```
Even with a mutex around each line separately, the gap **between** the check
and the act lets two goroutines through. Options:
- Hold the lock across check **and** act. That's simple, but it serialises
  slow I/O.
- **Record "in progress" under the lock**, release it, do the slow call, then
  publish the result. Latecomers **wait** for the first caller's result
  instead of starting their own. This is the singleflight idea from your
  concurrency drill 7.

### 8.5 Interface values are not magic atomics
- An interface value is two words (type and pointer). Swapping
  `r.saver = other` while another goroutine calls `r.saver.Save()` is a
  **data race**.
- **Set dependencies once in the constructor and never reassign.** Then
  sharing the struct across goroutines is safe.

### 8.6 Lock briefly, and copy what you need into locals
Two opposite mistakes, both found while writing the fake bank:

**Mistake 1: holding the lock too long.**
```go
f.mu.Lock()
defer f.mu.Unlock()   // held until return...
<-ctx.Done()          // ...including while waiting, so every other caller is stuck
```
A slow or hanging call blocks **everyone**, and they can't even notice their
own deadlines, because they're stuck at `Lock()`.

**Mistake 2: unlocking, then still reading shared fields.**
```go
f.mu.Lock()
f.calls++
f.mu.Unlock()
id := fmt.Sprintf("txn-%d", f.calls)   // ❌ another goroutine may have changed f.calls
```
That's a data race, and two calls can get the same ID.

**The pattern: snapshot under the lock, then work on the snapshot.**
```go
f.mu.Lock()
f.calls++
n := f.calls          // "my" number, copied into a local variable
f.mu.Unlock()
// ...slow work here uses only n, never f.calls
```
- A **local variable belongs to one goroutine**, so nobody else can change it.
- The lock covers only the **read and write of shared fields**, never the
  slow part (I/O, waiting, sleeping).
- **Write the shared field AND take the snapshot inside the same lock.**
  Copying `f.calls + 1` into a local without writing it back means the
  counter never moves.

### 8.7 Your toolbox
- `go test -race ./...` detects unsynchronised access at runtime. Run it on
  every concurrent test.
- `go vet` catches copied mutexes (copylocks).
- `sync.WaitGroup` waits for N goroutines; `t.Errorf` (not `t.Fatalf`) is
  safe inside goroutines.

---

## 9. When to put an interface at a boundary: the LLD checklist

Create a consumer-side interface when **at least one** of these is true:
- [ ] It talks to the **outside world**: bank, database, HTTP, queue, file
      system, **clock**, random numbers.
- [ ] You need a **fake** to test failure paths (timeout, decline, outage).
- [ ] There are or will be **multiple real implementations** (two bank
      providers).

Don't create one when:
- [ ] There's one implementation, it's pure in-process logic, and it's easy
      to test directly.
- [ ] You'd be copying the provider's **entire** method list ("an interface
      for every struct", Drill 5).

---

## 10. Interview answer templates

**"Why is this an interface and not the concrete client?"**
> "Because the processor only needs one capability, charging, and I want to
> test its retry and timeout logic without a real bank. So the processor's
> package defines a one-method interface. The real client fits it
> implicitly, and a compile-time check proves that. In tests I pass a
> scripted fake."

**"Why does the interface live in the processor package, not the bank package?"**
> "The consumer knows what it needs. If the bank package defined it, it
> would list all six methods, every fake would need all six, and adding a
> method on their side would break my fakes. Consumer-side keeps it small
> and keeps dependencies pointing one way."

**"What if the bank client gains a method?"**
> "Nothing happens to us. Our interface doesn't list it. That's the benefit
> of implicit satisfaction plus consumer-side definitions."

**"Is it safe to call concurrently?"**
> "The interface doesn't promise that, so I document it as a contract. The
> processor protects its own shared state with a mutex, and the fake does
> too. I run the tests with `-race`."

---

## 11. One-line summaries to memorise

1. Interfaces belong to the **consumer**.
2. **Accept interfaces, return structs.**
3. The smallest interface that works is the best one.
4. `main` wires the real thing; tests wire fakes.
5. `var _ I = (*T)(nil)` proves `T` still fits.
6. A fake honours `ctx` and is goroutine-safe.
7. Holds a mutex, so use a **pointer receiver**.
8. Check-then-act needs the check **and** the act to be one atomic step, or
   an "in progress" marker.
9. Lock briefly: update the shared field and copy what you need into a local
   inside the lock, then do the slow work on the local.
