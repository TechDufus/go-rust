use std::ops::{Add, Deref, Div, Mul};

// 1. E0191 is checked inside type aliases (even when E0038 is skipped).
trait Basic {
    type Bar;
}
type AliasMissing = dyn Basic;

trait NotDynWithAssoc {
    type Bar;
    fn static_fn();
}
type AliasNotDyn = dyn NotDynWithAssoc;

// 2. Std traits with required associated types.
fn bad_iter(_: &dyn Iterator) {}
fn bad_deref(_: &dyn Deref) {}
trait MulDiv<Rhs>: Mul<Rhs> + Div<Rhs> {}
type BadMulDiv<Rhs> = dyn MulDiv<Rhs>;

// 3. Shadowed associated types from user and std supertraits.
trait Super {
    type X;
}
trait Sub: Super {
    type X;
}
fn bad_shadow_user(_: &dyn Sub<X = u32>) {}

trait NewIter: Iterator {
    type Item;
}
fn bad_shadow_std(_: &dyn NewIter<Item = u32>) {}

// 4. Multiple supertrait instantiations where only one binds the assoc type.
trait Sup<T> {
    type Assoc;
}
trait DynPair<A, B>: Sup<A, Assoc = A> + Sup<B> {}
fn bad_multi_subst(_: &dyn DynPair<i32, u32>) {}

// 5. Supertrait binding whose RHS mentions `Self` must still be specified.
trait Base {
    type Output;
}
trait Helper: Base<Output = <Self as Helper>::Target> {
    type Target;
}
fn bad_self_rhs(_: &dyn Helper<Target = i32>) {}

// 6. Valid look-alikes that must stay accepted.
fn ok_iter(_: &dyn Iterator<Item = u32>) {}
fn ok_fn(_: &dyn Fn(u32) -> i32) {}
fn ok_fn_unit(_: &dyn Fn()) {}
fn ok_add(_: &dyn Add<u32, Output = u32>) {}

trait SubFixed: Super<X = u32> {
    type X;
}
fn ok_shadow_fixed(_: &dyn SubFixed<X = i32>) {}

trait DynPairOk<A, B>: Sup<A, Assoc = A> + Sup<B, Assoc = B> {}
fn ok_multi_subst(_: &dyn DynPairOk<i32, u32>) {}

fn ok_self_rhs_given(_: &dyn Helper<Target = i32, Output = i32>) {}

// Same supertrait bound across two paths, each fixing a different assoc type.
trait Service {
    type Req;
    type Resp;
}
trait S1: Service<Req = u32> {}
trait S2: Service<Resp = i32> + S1 {}
fn ok_split_super(_: &dyn S2) {}

// Repeated supertrait: one mentions Self, another supplies concrete type.
trait ConstI32 {
    type Out;
}
impl<T: ?Sized> ConstI32 for T {
    type Out = i32;
}
trait NormalizingHelper: Base<Output = <Self as ConstI32>::Out> + Base<Output = i32> {
    type Target;
}
fn ok_repeated_concrete(_: &dyn NormalizingHelper<Target = i32>) {}

// Diamond supertrait hierarchy (same trait, same args).
trait DiamondTop {
    type V;
}
trait Left: DiamondTop {}
trait Right: DiamondTop {}
trait DiamondBot: Left + Right {}
fn ok_diamond(_: &dyn DiamondBot<V = u32>) {}

// Std subtraits sharing canonical `Iterator::Item`.
trait IterCombo: Iterator<Item = u32> + DoubleEndedIterator + ExactSizeIterator {}
fn ok_iter_combo(_: &dyn IterCombo) {}

fn main() {}
