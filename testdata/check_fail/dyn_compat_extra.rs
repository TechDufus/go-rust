use std::pin::Pin;
use std::rc::Rc;
use std::sync::Arc;

// 1. AsyncFn / AsyncFnMut are never dyn compatible (GAT CallRefFuture).
fn bad_async_fn(_: &dyn AsyncFn()) {}
fn bad_async_fn_mut(_: &dyn AsyncFnMut()) {}

// 2. C-variadic trait methods are not dyn compatible.
trait Variadic {
    unsafe extern "C" fn f(&self, ap: ...);
}
fn bad_variadic(_: &dyn Variadic) {}

// 3. Associated type bounds mentioning Self.
trait AssocSelfBound {
    type U: PartialEq<Self>;
}
fn bad_assoc_self_bound(_: &dyn AssocSelfBound<U = u32>) {}

// Valid look-alikes: Self::A projection in assoc bound, default PartialEq (Self = U),
// and where Self: Sized on the associated type.
trait OkAssocBounds {
    type A;
    type U: PartialEq<Self::A>;
    type V: PartialEq;
    type W: PartialEq<Self>
    where
        Self: Sized;
}
fn ok_assoc_bounds(_: &dyn OkAssocBounds<A = u32, U = u32, V = u32>) {}

// 4. Method where-clauses mentioning Self in trait bounds.
trait Marker {}
trait MethodSelfBound {
    fn f(&self)
    where
        Self: Marker;
}
fn bad_method_self_bound(_: &dyn MethodSelfBound) {}

trait Q<T: ?Sized> {}
trait MethodRhsSelf {
    fn f(&self)
    where
        u32: Q<Self>;
}
fn bad_method_rhs_self(_: &dyn MethodRhsSelf) {}

// Valid look-alikes: lifetime bound on Self, projection bound, or Self: Sized.
trait OkMethodWhere {
    type A;
    fn f<'a>(&self)
    where
        Self: 'a,
        Self::A: Copy;
    fn g(&self)
    where
        Self: Sized + Marker;
}
fn ok_method_where(_: &dyn OkMethodWhere<A = u32>) {}

// 5. Supertrait positional type args mentioning Self (direct, projection, or default).
trait Sup<T: ?Sized> {}
trait SupSelf: Sup<Self> {}
fn bad_sup_self(_: &dyn SupSelf) {}

trait SupProj: Sup<Self::K> {
    type K;
}
fn bad_sup_proj(_: &dyn SupProj<K = u32>) {}

trait SupDefault<R: ?Sized = Self> {
    type Out;
}
trait SubDefault: SupDefault<Out = ()> {}
fn bad_sub_default(_: &dyn SubDefault<Out = ()>) {}

// Valid look-alikes: overriding default, or Self in associated type binding.
trait SubDefaultOk: SupDefault<u32, Out = ()> {}
fn ok_sub_default(_: &dyn SubDefaultOk<Out = ()>) {}

trait SupAssoc {
    type A;
}
trait SubAssocSelf: SupAssoc<A = Self> {}
fn ok_sub_assoc_self(_: &dyn SubAssocSelf<A = u32>) {}

// 6. Non-supertrait trait where-clause mentioning Self.
trait TraitWhereSelf
where
    u32: Q<Self>,
{
    fn f(&self);
}
fn bad_trait_where_self(_: &dyn TraitWhereSelf) {}

// Valid look-alike: projection on LHS of trait where-clause.
trait OkTraitWhere
where
    Self::A: Copy,
{
    type A;
    fn f(&self);
}
fn ok_trait_where(_: &dyn OkTraitWhere<A = u32>) {}

// 7. Non-dispatchable explicit `self` receiver types.
trait BadRecvRefRc {
    fn f(self: &Rc<Self>);
}
fn bad_recv_ref_rc(_: &dyn BadRecvRefRc) {}

trait BadRecvBoxBox {
    fn f(self: Box<Box<Self>>);
}
fn bad_recv_box_box(_: &dyn BadRecvBoxBox) {}

// Valid look-alikes: Box<Self>, Rc<Self>, Arc<Self>, Pin<&Self>, Pin<Box<Self>>, alias.
type MyBox<T> = Box<T>;
trait OkReceivers {
    fn a(self: Box<Self>);
    fn b(self: Rc<Self>);
    fn c(self: Arc<Self>);
    fn d(self: Pin<&Self>);
    fn e(self: Pin<Box<Self>>);
    fn f(self: MyBox<Self>);
}
fn ok_receivers(_: &dyn OkReceivers) {}

// 8. Method projection `<Self as Tr>::Assoc` where `Tr` is not a matching supertrait.
struct TagA;
struct TagB;
trait Tagged<T> {
    type Out;
}
trait Mirror {
    type Assoc: ?Sized;
}
impl<T: ?Sized> Mirror for T {
    type Assoc = T;
}
trait AlmostSuper: Tagged<TagA, Out = u32>
where
    <Self as Mirror>::Assoc: Tagged<TagB>,
{
    fn f(&self) -> <Self as Tagged<TagB>>::Out;
}
fn bad_almost_super(_: &dyn AlmostSuper) {}

// Valid look-alike: projection of an actual supertrait.
trait RealSuper: Tagged<TagA, Out = u32> {
    fn f(&self) -> <Self as Tagged<TagA>>::Out;
}
fn ok_real_super(_: &dyn RealSuper) {}

// 9. `dyn Bad` inside a where-clause type is still checked (while type aliases are not).
trait NotDyn {
    fn f();
}
fn bad_where_dyn()
where
    &'static dyn NotDyn:,
{
}

type AliasNotChecked = dyn NotDyn;

fn main() {}
