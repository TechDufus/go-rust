#![allow(dead_code, unused_variables, unused_mut, unused_assignments, dropping_copy_types)]

use std::collections::HashMap;
use std::collections::HashSet;
use std::marker::PhantomData;
use std::ops::{BitXor, Deref, DerefMut, Index};

// 1. E0033 / E0308: destructuring `&dyn Trait` + valid look-alikes
trait DynTr {}
impl DynTr for isize {}

fn test_trait_obj_destructure() {
    // Valid look-alikes (n < m, or wildcard)
    let &_x = &(&1isize as &dyn DynTr);
    let &&_x = &&(&1isize as &dyn DynTr);
    let &_ = &1isize as &dyn DynTr;

    // Invalid: n == m (E0033), n > m (E0308)
    let &x = &1isize as &dyn DynTr;
    let &&y = &1isize as &dyn DynTr;
}

// 2. E0080: reading partially overwritten pointer in const eval + valid look-alike
const VALID_PARTIAL_UNREAD: () = {
    let mut p = &42;
    unsafe {
        let ptr: *mut _ = &mut p;
        *(ptr as *mut u8) = 123;
    }
};

const INVALID_PARTIAL_READ: () = {
    let mut p = &42;
    unsafe {
        let ptr: *mut _ = &mut p;
        *(ptr as *mut u8) = 123;
    }
    let _x = *p;
};

// 3. E0503: nested match borrowing discriminant of multi-variant enum + valid single-variant look-alike
enum SingleVar {
    V(String, String),
}
fn valid_single_variant_match(x: &mut SingleVar) {
    match x {
        &mut SingleVar::V(ref mut y, _) => match x {
            &mut SingleVar::V(_, ref mut z) => {
                let _y = y;
                let _z = z;
            }
        },
    }
}
fn invalid_multi_variant_match(x: &mut Result<String, String>) {
    match x {
        &mut Ok(ref mut y) => match x {
            &mut Err(ref mut z) => {
                let _y = y;
                let _z = z;
            }
            _ => {}
        },
        _ => {}
    }
}

// 4. E0503: NLL match fake edges + valid reversed-arm look-alike
fn test_match_fake_edges(y: &mut (bool, bool)) {
    let r = &mut y.1;
    match y {
        (true, _) => drop(r),
        (false, true) => {}
        (false, _) => {}
    }

    let r = &mut y.1;
    match y {
        (false, true) => {}
        (true, _) => drop(r),
        (false, _) => {}
    }
}

// 5. E0308: `&{ S }` passed where `&Sized` expected + valid `&S` and `&{ Unsized }` look-alikes
struct SizedDeref;
impl Deref for SizedDeref {
    type Target = u32;
    fn deref(&self) -> &u32 {
        &42
    }
}
struct UnsizedDeref;
impl Deref for UnsizedDeref {
    type Target = str;
    fn deref(&self) -> &str {
        "ok"
    }
}
fn take_u32(_: &u32) {}
fn take_str(_: &str) {}
fn test_coerce_block_tail() {
    take_u32(&SizedDeref);
    take_str(&{ UnsizedDeref });
    take_u32(&{ SizedDeref });
}

// 6. E0308: subtyping inhibits DerefMut coercion + valid covariant Deref look-alike
type SupFn = fn(&'static ());
type SubFn = for<'a> fn(&'a ());
struct FnBox<S>(PhantomData<S>);
impl Deref for FnBox<SubFn> {
    type Target = FnBox<SupFn>;
    fn deref(&self) -> &FnBox<SupFn> {
        unimplemented!()
    }
}
impl DerefMut for FnBox<SubFn> {
    fn deref_mut(&mut self) -> &mut FnBox<SupFn> {
        unimplemented!()
    }
}
fn valid_covariant_fnbox(x: &FnBox<SubFn>) -> &FnBox<SupFn> {
    x
}
fn invalid_invariant_fnbox(x: &mut FnBox<SubFn>) -> &mut FnBox<SupFn> {
    x
}

// 7. E0308: braced macro const generic arg mismatch + valid look-alike
macro_rules! const_n {
    () => {
        N
    };
}
struct ConstWrap<const N: usize>;
fn valid_const_macro<const N: usize>() -> ConstWrap<{ const_n!() }> {
    ConstWrap::<N>
}
fn invalid_const_macro<const N: usize>() -> ConstWrap<{ const_n!() }> {
    ConstWrap::<1>
}

// 8. E0309: RPIT capturing unbounded type param + valid bounded look-alike
trait EmptyTr {}
struct UnitFoo;
impl EmptyTr for UnitFoo {}
fn rpit_helper<'x, P>(_p: P, x: &'x UnitFoo) -> &'x impl EmptyTr {
    x
}
fn valid_rpit_capture<'t, T: 't>(p: T, x: &'t UnitFoo) -> &'t impl EmptyTr {
    rpit_helper(p, x)
}
fn invalid_rpit_capture<'t, T>(p: T, x: &'t UnitFoo) -> &'t impl EmptyTr {
    rpit_helper(p, x)
}

// 9. E0478: struct mutual lifetime bound + valid look-alike
struct OuterLt<'a, 'b, A>(PhantomData<&'a &'b A>);
struct InnerLt<'a, 'b, T>(&'b mut OuterLt<'a, 'b, T>);
trait HasAssocBar {
    type Bar;
}
trait HasAssocBarOk {
    type Bar;
}
impl<'a: 'b, 'b, T> HasAssocBarOk for OuterLt<'a, 'b, T> {
    type Bar = InnerLt<'a, 'b, T>;
}
impl<'a, 'b, T> HasAssocBar for OuterLt<'a, 'b, T> {
    type Bar = InnerLt<'a, 'b, T>;
}

// 10. E0621: invariant trait lifetime call + valid explicit lifetime look-alike
trait GetVal<T> {
    fn get_val(&self) -> T;
}
fn pick_val<'b, G: GetVal<&'b i32>>(g: &'b G, _: &'b i32) -> i32 {
    *g.get_val()
}
fn valid_pick_val<'a, G: GetVal<&'a i32>>(g: &'a G) -> i32 {
    pick_val(g, &22)
}
fn invalid_pick_val<'a, G: GetVal<&'a i32>>(g: &G) -> i32 {
    pick_val(g, &22)
}

// 11. E0716: transitive outlives with `&mut temp`
fn outlives_trans<'a: 'b, 'b, T: 'a>(_: T) {}
fn invalid_temp_outlives<'b>() {
    outlives_trans::<'_, 'b, _>(&mut 1u32);
}

// 12. E0283: duplicate lifetime where-clause with blanket ref impl + valid single look-alike
trait BlanketFoo {}
impl<'a, T> BlanketFoo for &'a T {}
struct ValidCtx<'a>(&'a ())
where
    &'a (): BlanketFoo;
struct InvalidCtx<'a>(&'a ())
where
    &'a (): BlanketFoo,
    &'static (): BlanketFoo;

// 13. E0282 / E0790: RPIT Result with From::from vs concrete Err look-alike
fn valid_rpit_result(b: bool) -> Result<(), impl std::fmt::Debug> {
    if b {
        return Err("concrete");
    }
    Ok(())
}
fn invalid_rpit_result() -> Result<(), impl std::fmt::Debug> {
    Err(From::from("foo"))
}

// 14. E0282: nested RPIT ref-depth mismatch vs valid defining look-alike
trait UpcastTr<T> {}
impl<T, U> UpcastTr<T> for U {}
fn valid_upcast() -> &'static (dyn UpcastTr<impl Sized> + Send) {
    if false {
        let x = valid_upcast();
        let _: &'static dyn UpcastTr<()> = x;
    }
    todo!()
}
fn invalid_upcast() -> &'static (dyn UpcastTr<impl Sized> + Send) {
    if false {
        let x = invalid_upcast();
        let _: &'static dyn UpcastTr<()> = &x;
    }
    todo!()
}

// 15. E0282: ambiguous binary op with `.into()` RHS
struct XorS;
trait XorP {
    type I: Into<u64> + Into<XorS>;
}
impl BitXor for XorS {
    type Output = XorS;
    fn bitxor(self, _: Self) -> Self {
        XorS
    }
}
impl<'a> BitXor<&'a XorS> for XorS {
    type Output = XorS;
    fn bitxor(self, _: &'a XorS) -> Self {
        XorS
    }
}
fn invalid_xor_into<T: XorP>(idx: T::I) {
    let _iv = XorS ^ idx.into();
}

// 16. E0599: HashSet with non-BuildHasher
fn invalid_hashset_hasher() {
    let h = HashSet::<usize, usize>::with_hasher(0);
    h.insert(1);
}

// 17. E0608: bad Index closure missing `&` annotation vs valid look-alike
struct IdxMap<T, F> {
    f: F,
    inner: T,
}
impl<T, F, Idx> Index<Idx> for IdxMap<T, F>
where
    T: Index<Idx>,
    F: FnOnce(&T, Idx) -> Idx,
{
    type Output = T::Output;
    fn index(&self, _: Idx) -> &Self::Output {
        todo!()
    }
}
fn test_bad_index() {
    let _ok = IdxMap { inner: [0_usize], f: |_: &_, i: usize| i }[0];
    let _bad = IdxMap { inner: [0_usize], f: |_, i: usize| i }[0];
}

// 18. Noncode: max_by_key returning HRTB-borrowed ref vs valid deref look-alikes
fn test_max_by_key() {
    let m: HashMap<i32, i32> = HashMap::new();
    let _ok1 = m.iter().max_by_key(|(_, v)| *v);
    let _ok2 = m.iter().max_by_key(|&(_, v)| v);
    let _bad = m.iter().max_by_key(|(_, v)| v);
}

fn main() {}
