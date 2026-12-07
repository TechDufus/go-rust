// Pinned regression tests for Wave 8 parser recovery (matching rustc line:col & codes).

// `Self` as generic parameter recovers so recursive struct triggers E0072.
struct SelfParam<Self>(Self);

// `where:` extra colon recovers so missing trait triggers E0405.
enum BadWhere<T>
where:
    T: MissingTrait,
{
    A(T),
}

// Leading `&` on trait bound recovers so E0405 fires.
fn ref_bound(_: impl &MissingRefTrait) {}

// `fn<T>(T)` fn pointer with generics recovers so E0425 fires.
fn test_fn_ptr_generics() {
    type Id = fn<T>(T) -> T;
}

// `x::<#[a] y>` attribute on generic arg recovers so E0425 fires.
fn test_attr_generic_arg() {
    let _ = missing_fn::<#[a] MissingTy>;
}

// `foo(|_|)` closure missing body recovers so E0425 fires.
fn test_empty_closure() {
    missing_closure_fn(|_|);
}

// `pub(crate::m) fn` missing `in` emits E0704.
mod inner_mod {}
pub(crate::inner_mod) fn bad_vis() {}

// `fn` keyword in trait bound recovers cleanly.
fn takes_fn(_: impl fn() -> i32) {}

// `let` before struct fields recovers field names cleanly.
struct LetFields {
    let x: i32,
    let y: i32,
}

fn main() {}
