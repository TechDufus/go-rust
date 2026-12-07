// Pinned hard-error tests for noncode_extra.go covering RPIT precise capturing,
// GAT outlives, unions, const-eval, const-generics, casts, privacy, dyn trait
// Sized methods, repr packed+align, async Send, trait-impl lifetime mismatches,
// variance on trait bounds, and valid look-alikes that must stay accepted.
#![allow(dead_code, unused_variables, unreachable_patterns, unused_parens)]

use std::future::Future;

// --- 1. RPIT precise capturing (`use<...>`) & GAT outlives ---
fn use_forgot_ty<T>() -> impl Sized + use<> {}
fn use_forgot_const<const C: usize>() -> impl Sized + use<> {}
fn use_ok_ty_const<'a, T, const C: usize>(_: &'a ()) -> impl Sized + use<T, C> {}

trait GatBad {
    type Item<'x>;
    fn iter<'a>(&'a self) -> Self::Item<'a>;
}
trait GatOk {
    type Item<'x>
    where
        Self: 'x;
    fn iter<'a>(&'a self) -> Self::Item<'a>;
}

// --- 2. Unions, Const Eval, Casts ---
union EmptyUnion {}
#[derive(Copy, Clone, Eq)]
union ValidUnion {
    a: u8,
}
impl PartialEq for ValidUnion {
    fn eq(&self, _: &Self) -> bool {
        true
    }
}

const fn bad_cmp_fn_ptr(a: fn(), b: fn()) -> bool {
    a == b
}
const fn mk_fn_ptr() -> fn() {
    || {}
}
const CALL_FN_PTR: () = mk_fn_ptr()();

enum DropEnum {
    A = 0,
}
impl Drop for DropEnum {
    fn drop(&mut self) {}
}
enum PlainEnum {
    A = 0,
}

// --- 3. Privacy, Dyn Sized Method, Repr packed+align ---
mod priv_mod {
    #[derive(Default)]
    pub struct WithPriv {
        pub vis: bool,
        hidden: bool,
    }
}

pub trait DynSizedTr {
    fn sized_only(&self)
    where
        Self: Sized;
    fn dyn_ok(&self);
}

#[repr(C, align(16))]
#[derive(Copy, Clone)]
struct AlignedC(i32);
#[repr(C, packed)]
struct PackedBad(AlignedC);
#[repr(align(16))]
#[derive(Copy, Clone)]
struct AlignedRust(i32);
#[repr(packed)]
struct PackedRustOk(AlignedRust);

// --- 4. Async Send, Trait-Impl Lifetimes, Variance ---
fn async_unsend<T: Send, U>(a: T, b: U) -> impl Future<Output = (T, U)> + Send {
    async { (a, b) }
}
fn async_send_ok<T: Send, U: Send>(a: T, b: U) -> impl Future<Output = (T, U)> + Send {
    async { (a, b) }
}

trait LtMismatchTr {
    fn pick<'a>(x: &i32, y: &'a i32) -> &'a i32;
}
impl LtMismatchTr for () {
    fn pick<'a>(x: &'a i32, y: &'a i32) -> &'a i32 {
        x
    }
}

trait InvTr {
    fn get() -> Self;
}
fn impls_inv<G: InvTr>() {}
fn var_bad<'min, 'max, G>()
where
    'max: 'min,
    G: 'max,
    &'max G: InvTr,
{
    impls_inv::<&'min G>();
}

fn call_dyn(x: &dyn DynSizedTr) {
    x.sized_only();
    x.dyn_ok();
}

fn main() {
    let de = DropEnum::A;
    let _ = de as u32;
    let pe = PlainEnum::A;
    let _ = pe as u32;

    let priv_mod::WithPriv { vis } = priv_mod::WithPriv::default();
    let priv_mod::WithPriv { vis: _, .. } = priv_mod::WithPriv::default();
}
