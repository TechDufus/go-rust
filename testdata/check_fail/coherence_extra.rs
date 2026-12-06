#![crate_type = "lib"]

use std::ops::DerefMut;
use std::panic::RefUnwindSafe;
use std::pin::Pin;

// 1. Duplicate derives and derive vs explicit impl.
#[derive(Copy, Clone)]
#[derive(Copy, Clone)]
pub enum DupDerive {}

#[derive(Clone, Clone)]
pub struct DupSameAttr;

#[derive(PartialEq)]
pub struct DeriveVsImpl;
impl PartialEq for DeriveVsImpl {
    fn eq(&self, _: &Self) -> bool {
        true
    }
}

// Valid look-alike: PartialEq<u32> does not overlap derived PartialEq<Self>.
#[derive(PartialEq)]
pub struct DeriveOk;
impl PartialEq<u32> for DeriveOk {
    fn eq(&self, _: &u32) -> bool {
        true
    }
}

// 2. Fundamental types (Box<U>, &U, Pin<U>) with uncovered type params.
pub trait Sugar {}
pub trait Sweet {}
impl<T: Sugar> Sweet for T {}
impl<U: Sugar> Sweet for Box<U> {}
impl<U> Sweet for Option<U> {} // valid: Option is not fundamental
pub struct Local;
impl Sweet for Box<Local> {} // valid: Local is concrete

pub trait Trait1<X> {}
pub trait Trait2<X> {}
pub struct A;
impl<X, T: Trait2<X>> Trait1<X> for T {}
impl<X> Trait1<Box<X>> for A {}
impl<X> Trait1<Option<X>> for A {} // valid: Option is not fundamental

pub trait DerefMutOverlap {}
impl<T: DerefMut> DerefMutOverlap for T {}
impl<U> DerefMutOverlap for &U {}

pub trait DerefMutOk {}
impl<T: DerefMut> DerefMutOk for T {}
impl DerefMutOk for &Local {} // valid: Local is concrete

pub trait PinOverlap {}
impl<T: Sugar> PinOverlap for T {}
impl<U> PinOverlap for Pin<U> {}

// 3. Foreign traits on non-local / covered-local types.
pub struct S;
impl From<()> for S {
    fn from(_: ()) -> Self {
        S
    }
}
impl<I: Iterator<Item = ()>> From<I> for S {
    fn from(_: I) -> Self {
        S
    }
}

pub struct MyType;
pub trait CopyOverlap {}
impl<T: Copy> CopyOverlap for T {}
impl CopyOverlap for Box<(MyType,)> {}
impl CopyOverlap for Box<MyType> {} // valid: MyType is uncovered local

pub trait IterOverlap {}
impl<T: Iterator + ?Sized> IterOverlap for T {}
impl IterOverlap for Option<Local> {}
impl IterOverlap for Local {} // valid: Local is uncovered local
impl IterOverlap for dyn Sugar {} // valid: dyn LocalTrait is local

pub trait FnValid {}
impl<T: Fn()> FnValid for T {}
impl FnValid for () {} // valid: Fn is not upstream-implementable for ()

// 4. Std auto traits on local struct vs dyn Trait vs explicit impl.
pub trait AutoOverlap {}
impl<T: RefUnwindSafe + ?Sized> AutoOverlap for T {}
impl AutoOverlap for Local {}
impl AutoOverlap for dyn Sugar {} // valid: dyn Sugar does not list RefUnwindSafe

// 5. core's DerefMut for Pin<Ptr>.
pub trait SomeTrait {}
impl<'b> DerefMut for Pin<&'b dyn SomeTrait> {
    fn deref_mut(&mut self) -> &mut Self::Target {
        unimplemented!()
    }
}

// 6. Associated-type projections & where assoc equalities.
pub trait Storage {
    type Error;
}
pub struct MyError<S: Storage>(S::Error);
impl<S: Storage> From<S::Error> for MyError<S> {
    fn from(e: S::Error) -> Self {
        MyError(e)
    }
}

pub trait Bar {
    type Output;
}
impl Bar for i32 {
    type Output = i32;
}
impl Bar for u32 {
    type Output = u64;
}
pub trait ProjFoo<P> {}
impl ProjFoo<i32> for i32 {}
impl ProjFoo<i32> for u32 {} // valid: <u32 as Bar>::Output = u64 != i32
impl<A: Bar> ProjFoo<A::Output> for A {}

pub trait Mirror {
    type Assoc;
}
impl<T> Mirror for T {
    type Assoc = T;
}
pub trait MirrorOverlap {}
impl<T> MirrorOverlap for T where (): Mirror<Assoc = T> {}
impl<T: Iterator> MirrorOverlap for T {}

pub trait MirrorOk {}
impl<T> MirrorOk for T where (): Mirror<Assoc = T> {}
impl MirrorOk for u32 {} // valid: (): Mirror<Assoc = T> forces T = ()

pub trait LocalToOwned {
    type Owned;
}
impl LocalToOwned for str {
    type Owned = i8;
}
pub trait AssocBoundHit {}
impl<T: LocalToOwned<Owned = i8> + ?Sized> AssocBoundHit for T {}
impl AssocBoundHit for str {}

pub trait AssocBoundMiss {}
impl<T: LocalToOwned<Owned = u16> + ?Sized> AssocBoundMiss for T {}
impl AssocBoundMiss for str {} // valid: Owned is i8, not u16

// 7. Unnormalizable projections in where clauses.
pub trait WhereBound {}
pub trait WithAssoc<'a> {
    type Assoc;
}
pub trait UnnormProj {}
impl<T> UnnormProj for T
where
    for<'a> T: WithAssoc<'a>,
    for<'a> Box<<T as WithAssoc<'a>>::Assoc>: WhereBound,
{
}
impl<T> UnnormProj for Box<T> {}

pub trait UnnormProjOk {}
impl<T> UnnormProjOk for T
where
    for<'a> T: WithAssoc<'a>,
    for<'a> Option<<T as WithAssoc<'a>>::Assoc>: WhereBound,
{
}
impl<T> UnnormProjOk for Box<T> {} // valid: Option is not fundamental

// 8. Valid look-alike: supertrait knowability keeps disjoint impls apart.
pub trait Super {}
pub trait Sub<T>: Super {}
pub trait SuperKnowable<T> {}
impl<T, U: Sub<T>> SuperKnowable<T> for U {}
impl<T> SuperKnowable<T> for () {}
