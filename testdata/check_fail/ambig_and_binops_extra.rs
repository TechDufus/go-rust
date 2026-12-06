use std::ops::{Add, Mul};
use std::rc::Rc;

// --- E0034: concrete, autoderef, generic bounds, supertraits, dyn, assoc items ---
trait T1 {
    fn m(self);
    fn ref_m(&self) {}
    fn assoc() {}
    const ID: i32 = 1;
}
trait T2 {
    fn m(self);
    fn ref_m(&self) {}
    fn assoc() {}
    const ID: i32 = 2;
}

struct Both;
impl T1 for Both {
    fn m(self) {}
}
impl T2 for Both {
    fn m(self) {}
}

impl T1 for i32 {
    fn m(self) {}
}
impl T2 for i32 {
    fn m(self) {}
}

// Valid look-alike: inherent method wins at the same receiver mode.
struct InherentWins;
impl InherentWins {
    fn ref_m(&self) {}
    fn assoc() {}
}
impl T1 for InherentWins {
    fn m(self) {}
}
impl T2 for InherentWins {
    fn m(self) {}
}

// Valid look-alike: step-0 `&RefWins` impl beats step-1 `RefWins` impl.
struct RefWins;
trait RefA {
    fn pick(&self) {}
}
trait RefB {
    fn pick(&self) {}
}
impl RefA for &RefWins {}
impl RefB for RefWins {}

trait Sup {
    fn shadowed(&self) {}
}
trait Sub: Sup {
    fn shadowed(&self) {}
}

trait DynTr {
    fn dyn_m(&self);
    fn dyn_ok(&self);
}
impl<'a> dyn DynTr + 'a {
    fn dyn_m(&self) {}
    fn dyn_ok(&mut self) {}
}

fn test_e0034<T: T1 + T2, U: Sub>(t: T, u: U, d: &dyn DynTr, r: &Both, rw: &RefWins, iw: InherentWins) {
    Both.m(); // E0034
    r.ref_m(); // E0034 via &Both autoderef
    t.ref_m(); // E0034 from bounds
    u.shadowed(); // E0034 from supertrait
    d.dyn_m(); // E0034: dyn inherent vs trait
    Both::assoc(); // E0034: associated fn
    let _ = <i32>::ID; // E0034: associated const

    // Valid look-alikes:
    iw.ref_m();
    InherentWins::assoc();
    rw.pick();
    d.dyn_ok();
}

// --- E0659: single-segment use, type-alias globs, uniform paths ---
mod e659_aliases {
    mod a {
        pub type A = u8;
    }
    mod b {
        pub type A = u8;
    }
    pub use self::a::*;
    pub use self::b::*;
}

mod e659_use_alias {
    use crate::e659_aliases::A; // E0659
    pub fn use_it(_: A) {}
}

mod e659_single {
    enum E1 {
        V,
    }
    enum E2 {
        V,
    }
    use self::E1::*;
    use self::E2::*;
    use V; // E0659
}

mod e659_macro_std {
    pub use std::io; // E0659
    macro_rules! mk {
        () => {
            mod std {
                pub struct io;
            }
        };
    }
    mk!();
}

// Valid look-alike: direct (non-macro) `mod std` shadows extern prelude.
mod e659_direct_std_ok {
    mod std {
        pub struct io;
    }
    pub use std::io;
}

mod e659_core_holder {
    pub mod core {}
}
mod e659_glob_core {
    use core; // E0659
    use crate::e659_core_holder::*;
}

// --- E0369 & PartialOrd E0277 ---
struct OnlyRefMul;
impl Mul for &OnlyRefMul {
    type Output = OnlyRefMul;
    fn mul(self, _rhs: Self) -> OnlyRefMul {
        OnlyRefMul
    }
}

struct NeedEq<T>(T);
impl<T: Eq> PartialEq for NeedEq<T> {
    fn eq(&self, _other: &Self) -> bool {
        true
    }
}

#[derive(Debug)]
struct NoEq;

#[derive(PartialEq)]
struct BadRc {
    cb: Rc<dyn Fn()>, // E0369
}

#[derive(PartialEq)]
struct OnlyEq;
#[derive(PartialEq, PartialOrd)]
struct BadOrd(OnlyEq); // E0277

trait BaseCmp: PartialOrd {}
trait TransCmp: BaseCmp {}

fn test_e0369_generic<T, U: PartialEq, V: Eq, W: TransCmp, N: Add<i32>>(
    x: T,
    rx: &T,
    s: &[T],
    u_slice: &[U],
    ne_bad: NeedEq<U>,
    ne_ok: NeedEq<V>,
    w: W,
    n: N,
) {
    let _ = x + 1; // E0369
    let _ = rx * rx; // E0369
    let _ = s == s; // E0369
    let _ = ne_bad == ne_bad; // E0369

    // Valid look-alikes:
    let _ = u_slice == u_slice;
    let _ = ne_ok == ne_ok;
    let _ = w < w;
    let _ = n + 1;
}

fn test_e0369_concrete(rm: &mut OnlyRefMul, rf: &OnlyRefMul, b: &mut bool) {
    let _ = rm * rf; // E0369
    let _ = true * b; // E0369
    let _ = i32::max - 42; // E0369
    let v1 = vec![NoEq];
    let v2 = vec![NoEq];
    assert_eq!(v1, v2); // E0369

    // Valid look-alikes:
    let _ = rf * rf;
    let ok1 = vec![1i32];
    let ok2 = vec![1i32];
    assert_eq!(ok1, ok2);
}

fn main() {}
