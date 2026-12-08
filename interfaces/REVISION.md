# My Go revision sheet: the things I got wrong or forgot

One place for every gap found during the interfaces drills (1–5). Read this
before an interview. Each item says **what I got wrong**, **the rule**, and
**a tiny example**.

---

## 1. Go basics

### 1.1 Capital letter = exported (visible outside the package)
- `Money`, `NewMoney`, `Amount` are **exported**: other packages can use them.
- `money`, `validate`, `amount` are **unexported**: only this package sees them.
- There's no `public`/`private` keyword; **the first letter decides**, for
  types, functions, methods, fields and constants.
- ⚠ Don't export a function that returns an unexported type
  (`func NewMoney() money`). Callers can't even name what they got back.

### 1.2 Unused variables and imports are compile errors
- `declared and not used: s` means you declared it but never read it. Use it
  or delete it.
- `"errors" imported and not used` means remove the import.
- Don't silence it with `_ = s`; that hides a real gap.

### 1.3 `string(rune(n))` is NOT "number to text"
```go
string(rune(2))            // "\x02", an invisible control character ❌
string(rune(65))           // "A"
fmt.Sprintf("txn-%d", 2)   // "txn-2" ✅
strconv.Itoa(2)            // "2" ✅
```

### 1.4 `_test.go` files only exist during `go test`
- Anything declared in `fake_test.go` is **invisible** to `go build` and
  `main.go`.
- Interfaces that production code uses go in **non-test** files.

### 1.5 Interfaces are types, so they can go anywhere a type goes
- Struct fields (`client PaymentGateway`), parameters, variables, slices
  (`[]Notifier`), map values, return types.

---

## 2. Receivers and method sets (got this wrong TWICE: drills 1 and 3)

| Method declared as | `T{}` fits the interface? | `&T{}` fits? |
|---|---|---|
| `func (x T) M()` | ✅ | ✅ |
| `func (x *T) M()` | ❌ | ✅ |

- **Only the receiver decides.** Not whether the struct is empty, not
  whether it has fields. Look for the `*`.
- **Why:** a pointer method may mutate. An interface holding a plain `T`
  would hold a **copy**, and writes would vanish, so Go refuses.
- `e.Notify()` on a variable compiles even with a pointer receiver
  (Go auto-takes `&e`), but **storing `e` in an interface doesn't**.
- **Choose:** a **pointer** receiver if it mutates, holds a mutex, or is
  big. Otherwise a **value** receiver (both forms then work).

---

## 3. Values vs pointers (the "photocopy vs address" rule)

- Assigning or passing a struct makes a **full copy**. Changing the copy
  doesn't change the original.
  - Drill 1: a value receiver appended to a copy, so `len(SendLog)` stayed 0.
- Map values are copies too: in `map[string]pending`, everyone reading gets
  their own copy. Use `map[string]*pending` when someone writes and others
  must **see** it.
- **Owning data from a caller:** copy it in, then point at **your** copy.
  ```go
  own := make([]Spot, len(spots)); copy(own, spots)
  for i := range own { ptrs[i] = &own[i] }   // ✅ not &spots[i]
  ```
- **Value type or pointer type?**
  - **Value** when it's data that never changes after creation: methods
    return a **new** value instead of modifying (`money.Add` returns a new
    `money`, like `5 + 3` doesn't change the 5). Examples: `money`, `Point`,
    `time.Time`.
  - **Pointer** when it's a *thing* that changes, has an identity everyone
    must share (the same Alice wallet in repo, service and test), or holds a
    mutex (`Wallet`, `ParkingLot`, `Processor`).
- Loop variable: since Go 1.22, `for _, s := range xs { &s }` gives a fresh
  `s` per iteration. Before 1.22, all `&s` pointed at the same variable.

---

## 4. Struct fields vs method parameters

> **Fields = what the object keeps** (configuration, set once).
> **Parameters = what it's told on each call.**

- `HourlyPricing.Rates` is kept, so it's a **field**.
- `spots`, `v`, `stay` change every call, so they're **parameters**.
- A stateless strategy is `struct{}`.

---

## 5. nil, interfaces and errors (drill 2)

- An interface value is a box `[type | pointer]`. It's `nil` only when
  **both** slots are empty.
- Returning a nil `*MyErr` through `error` fills the type slot, so
  `err != nil` is **true**. On success, write a **literal `return nil`**.
- `errors.Is` compares **identity** (`==`), or asks a custom `Is()` method,
  walking the chain via `Unwrap()`. It **never compares strings**.
- Sentinel (`ErrX`) answers "is it this one?" → `errors.Is`. Custom type
  carries data → `errors.As`.
- Wrap with `%w`, context first: `fmt.Errorf("payment %s: %w", id, err)`.
  `%v` breaks the chain.
- **Unknown error means failure, never success.** In drill 4 an unmatched
  error fell through to `return success`. Only `err == nil` means success.
- "Empty" and "nil" are different: `&SMS{}` is a valid non-nil pointer to a
  zero-value struct.

---

## 6. Designing interfaces (drills 1, 3, 4, 5)

- **Describe behaviour, not data:** the interface is the method that
  varies (`Notify`), not the fields that differ (`From`, `AppID`).
- **Signature recipe:** a verb for the name, what it needs as params, what
  the caller needs back as the return. A method with no return value can't
  tell the caller anything.
- **One interface per question** ("which spot?" vs "how much?"). Different
  reasons to change means different interfaces.
- **Consumer-side:** define it where it's **used**, listing only the methods
  you **call today** (`Charge` only, not `Ping` "just in case").
- **Name by role, not by test vs prod:** `PaymentGateway`, not `FakeCharger`.
- **The 3-question test:** 2+ real implementations? An I/O boundary to fake?
  Consumer needs a subset? If all no, **use the concrete type**.
- **Accept interfaces, return structs** (drill 5). `func NewMemoryRepo()
  Repository` hid 8 of 10 methods from `main`. My first ideas were "add
  `Count` to the interface" (re-grows it, and breaks the 2-method fake) and
  "add another interface" (one implementation, nothing to fake: fails the
  3-question test). The real fix: **return `*MemoryRepo`**. The owner gets
  every method, and `NewService` still *accepts* the small interface.
  - **Fix the root cause** (the constructor hides methods), not the symptom
    (`Count` is missing). Look at the **return type** of every constructor.
- **Don't grow a shared interface for a new consumer** (drill 5: twice I said
  "just add it to `Repository`"). Every consumer and every fake then pays for
  methods it never uses, and a read-only job gains `Save`. Instead, build
  **small interfaces and combine them by embedding**:
  ```go
  type WalletReader interface { WalletGetter; WalletLister }
  type Repository   interface { WalletGetter; WalletSaver }
  ```
  Each consumer **accepts the smallest** one. The concrete `*MemoryRepo`
  fits all of them automatically. The fake for a `Save`-only consumer
  needs 1 method.
- **Type switch or interface method?**
  - **Type switch** when the set is closed and you own it: your 2 event
    types, and it must survive `nil`/`int` junk via `any` and `default`.
  - **Interface method** when others add types (partner channels, new
    payment methods). They add a type, and nobody edits your switch.
- **Type switch order:** concrete cases **before** interface cases. If
  `Deposited` gains `String()` and `case fmt.Stringer` comes first, the audit
  log silently prints `"DEP"`. No error, just wrong data.
- **Don't change a contract to add a feature:** add an optional interface
  plus a comma-ok type assertion, or a new function. Adding a method or
  parameter breaks every implementer or caller.

---

## 7. Context and timeouts (drill 4)

- `context.Background()` **never ends**. Passing it to something that waits
  on `ctx.Done()` hangs **forever**.
- Per-attempt limit: `tryCtx, cancel := context.WithTimeout(ctx, d)`. Use a
  **different name** from the caller's `ctx`, or you lose the ability to
  tell "my attempt timed out" from "the caller gave up".
- **In a loop, call `cancel()` right after the call**, not `defer cancel()`.
  `defer` runs at function end, so timers pile up.
- `cancel()` is a normal function call. It doesn't return or break; the
  code continues on the next line.
- ⚠ Order: create the ctx → **use** it → `cancel()`. Cancelling before the
  call hands over an already-dead context.
- Waiting on **one** channel: `<-ch`. On **two or more**: `select`.
- **Never trust a third party's SLA.** Your timeout is your protection.

---

## 8. Concurrency (weakest area: revise before the capstone)

- Reading a shared field while another goroutine writes it is a **data
  race**, even for a plain `int`. Lock reads too.
- **Lock briefly:** protect only the shared fields, never the slow part
  (I/O, waiting).
  - Too long: `defer Unlock()` while hanging blocks everyone.
  - Too short: unlock, then read the shared field again, which is a race.
- **Snapshot pattern:** inside the lock, update the field **and** copy what
  you need into a local; then work on the local.
  ```go
  f.mu.Lock(); f.calls++; n := f.calls; f.mu.Unlock()
  ```
- **Check-then-act race:** two goroutines both see "not done" and both act.
  Fix: under the lock, **mark "in progress" before unlocking**; latecomers
  wait.
- `close(ch)` wakes **every** waiter (broadcast); `ch <- x` wakes one.
- Writes made before `close(done)` are visible to anyone after `<-done`.
- Holding a lock across I/O serialises the whole service: at 200ms per call,
  that's 5 per second, total.
- A mutex's zero value is ready to use; no need to initialise it.
- Run `go test -race ./...`.

---

## 9. Idempotency and fintech habits

- Same payment ID gives the same result and is charged at most once, both
  sequentially (a results map) **and** concurrently (in-flight marker).
- **Cache successes only.** A declined payment must be retryable later.
- **Retry allow-list:** retry only known transient errors (`ErrUnavailable`,
  timeouts); stop on everything else. A deny-list retries new permanent
  errors forever.
- A fake **simulates** reality (slow banks still answer); the code under
  test **decides** policy (timeouts, retries).

---

## 10. "What if…" method for interview follow-ups

1. **State the rule** in one sentence ("a car is inside at most once").
2. **Which key** answers it (plate vs ticket ID)? Different keys mean
   different lookups.
3. Make each check **one lookup** (a map).
4. For every piece of data: **where is it written, and where is it
   removed?** Most bugs hide in the "removed" part.

Answer with **concrete numbers or a concrete scenario**, never just a pattern
name. "2×2 = 4 combined types vs 2+2", not "it's more maintainable."
