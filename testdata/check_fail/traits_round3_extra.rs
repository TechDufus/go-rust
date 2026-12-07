// Pinned regression tests for Wave 7 Round 3 traits, impls, generics & lifetime rules,
// along with valid look-alikes that must not be rejected.

use std::borrow::Borrow;
use std::marker::PhantomData;
use std::rc::Rc;

// --- E0091: unused type parameter in free type alias ---
type UnusedAlias<T> = u32;
type OkUsedAlias<T> = Option<T>;
type OkUnusedConst<const N: usize> = u32;
type OkUnusedLifetime<'a> = u32;

// --- E0128: forward / self reference in generic parameter defaults ---
struct FwdDefault<T = U, U = ()>(T, U);
struct SelfDefault<T = T>(T);
struct OkBackDefault<U = (), T = U>(T, U);

// --- E0116 & E0118: inherent impls on foreign / non-nominal types ---
impl Vec<u8> {}
struct LocalS;
type ForeignAlias = Rc<LocalS>;
impl ForeignAlias {}
impl<T> T {}
trait IdTr {
    type Out;
}
impl<T> IdTr for T {
    type Out = T;
}
impl <LocalS as IdTr>::Out {}
trait LocalDynTr {}
impl dyn LocalDynTr {} // valid look-alike

// --- E0120: Drop only for local structs/enums/unions ---
impl Drop for dyn LocalDynTr {
    fn drop(&mut self) {}
}
type LocalAlias = LocalS;
impl Drop for LocalAlias {
    fn drop(&mut self) {} // valid look-alike
}

// --- E0326: associated const type mismatch ---
trait ConstTr {
    const VAL: u32;
}
struct BadConst;
impl ConstTr for BadConst {
    const VAL: i32 = -1;
}
struct GoodConst;
impl ConstTr for GoodConst {
    const VAL: u32 = 1; // valid look-alike
}

// --- E0393: dyn Trait omitting type param with Self default ---
trait SelfDefaultTr<T = Self> {}
fn bad_dyn_default(_: &dyn SelfDefaultTr) {}
fn ok_dyn_explicit(_: &dyn SelfDefaultTr<()>) {}

// --- E0657: impl Trait capturing higher-ranked lifetime ---
trait Id<T> {}
trait Lt<'a> {}
impl<'a> Lt<'a> for () {}
impl<T> Id<T> for T {}
fn bad_capture_hrtb() -> Box<dyn for<'a> Id<impl Lt<'a>>> {
    Box::new(())
}

// --- E0582: unconstrained late-bound lifetime in associated type binding ---
trait HasAssoc {
    type Out;
}
fn bad_e0582<F: for<'a> HasAssoc<Out = &'a ()>>(_: F) {}
trait HasGat {
    type Gat<'a>;
}
fn ok_gat_hrtb<F: for<'a> HasGat<Gat<'a> = &'a ()>>(_: F) {} // valid look-alike

// --- E0477: associated type does not fulfill trait lifetime bound ---
trait StaticAssoc {
    type Item<'a>: 'static;
}
struct BadAssocLt;
impl StaticAssoc for BadAssocLt {
    type Item<'a> = &'a ();
}
struct OkAssocLt;
impl StaticAssoc for OkAssocLt {
    type Item<'a> = &'static (); // valid look-alike
}

// --- E0195: trait method early/late-bound lifetime mismatch ---
trait LtMethod {
    fn bar<'a, 'b: 'a>(x: &'a str, y: &'b str);
}
impl LtMethod for LocalS {
    fn bar<'a, 'b>(x: &'a str, y: &'b str) {}
}

// --- E0212: associated type from HRTB bound in item signature ---
trait HrtbAssoc<'a> {
    type A;
}
fn bad_hrtb_proj<I: for<'x> HrtbAssoc<'x>>(_: I::A) {}
fn ok_hrtb_proj_body<I: for<'x> HrtbAssoc<'x>>() {
    let _: Option<I::A> = None; // valid look-alike inside fn body
}

// --- E0228: ambiguous object lifetime default ---
trait ObjTr {}
struct Ref2<'a, 'b: 'a, T: 'a + 'b + ?Sized>(&'a &'b T);
struct Ref1<'a, T: 'a + ?Sized>(&'a T);
fn bad_obj_lt<'a, 'b>(_: Ref2<'a, 'b, dyn ObjTr>) {}
fn ok_obj_lt<'a, 'b>(_: Ref2<'a, 'b, dyn ObjTr + 'a>) {}
fn ok_obj_lt_override<'a, 'b>(_: Ref2<'a, 'b, Ref1<'a, dyn ObjTr>>) {}

// --- Valid look-alike for ADT-definition implied outlives (E0310) ---
struct OutlivesGood<'hr, 'scope: 'hr>(*mut (&'scope (), &'hr ()));
impl<'hr, 'scope> OutlivesGood<'hr, 'scope> {
    fn req<T: 'hr>(self) {}
}
fn takes_hr_good<'scope>(_: impl for<'hr> FnOnce(OutlivesGood<'hr, 'scope>)) {}
fn ok_e0310_implied<T>() {
    takes_hr_good(|p| p.req::<T>());
}

// --- E0277 checks ---
fn take_fnmut(_: impl FnMut(i32)) {}
fn bad_fn_mismatch(f: impl FnOnce(i32)) {
    take_fnmut(f);
}
fn ok_fn_match(f: impl Fn(i32)) {
    take_fnmut(f); // valid look-alike
}
trait ArrTr {
    fn foo();
}
impl ArrTr for [(); 1] {
    fn foo() {}
}
fn bad_arr_len() {
    <[(); 0] as ArrTr>::foo();
    <[(); 1] as ArrTr>::foo(); // valid look-alike
}
const BAD_BORROW: for<'a> fn(&'a &'static String) -> &'a str =
    <&'static String as Borrow<str>>::borrow;
struct UnsyncPtr(*const u8);
struct NeedSync<T: Sync>(PhantomData<T>);
fn bad_sync() {
    let _: NeedSync<UnsyncPtr> = unimplemented!();
}
fn bad_try_collect(v: &[i32]) -> Result<(), ()> {
    let _ = v.iter().collect::<Vec<_>>()?;
    Ok(())
}

// --- E0275: inductive blanket impl overflow ---
trait IndMagic {}
impl<T: IndMagic> IndMagic for T {}
fn req_magic<T: IndMagic>() {}
fn bad_inductive() {
    req_magic::<*mut ()>();
}

fn main() {}
