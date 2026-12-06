// E0275: trait-solver and well-formedness cycles (impl WF cycles on `Self::A`,
// directly recursive associated types, empty `where Self:` predicates on
// structs/enums, and inductive blanket-impl cycles), plus valid look-alikes.
#![allow(dead_code)]

// 1. Impl WF cycle: where-clause references `Self::A` of the trait being implemented.
trait Grault {
    type A;
}
impl<T: Grault> Grault for (T,)
where
    Self::A: Copy,
{
    type A = ();
}

// Valid look-alike: supertrait associated type or param's associated type.
trait Super {
    type S;
}
trait Sub: Super {}
impl Super for () {
    type S = ();
}
impl Sub for () where Self::S: Copy {}

trait Other {
    type A;
}
impl Other for () {
    type A = ();
}
impl<T: Other> Other for (T,)
where
    T::A: Copy,
{
    type A = ();
}

// 2. Directly recursive associated type.
trait Rec {
    type Item;
}
struct S;
impl Rec for S {
    type Item = <S as Rec>::Item;
}
struct Wrap<T>(T);
impl<T: Rec> Rec for Wrap<T> {
    type Item = <Wrap<T> as Rec>::Item;
}

// Valid look-alike: blanket impl projecting via param-env bound on bare `T`.
trait BoxedDsl<'a> {
    type Output;
}
impl<'a, T> BoxedDsl<'a> for T
where
    T: BoxedDsl<'a>,
{
    type Output = <T as BoxedDsl<'a>>::Output;
}

// 3. Struct with empty `where` predicate referencing `Self`.
struct SelfWF
where
    Self: ;
struct RefSelfWF
where
    for<'a> &'a mut Self: ;

// Valid look-alike: non-empty `where Self: Send`.
struct OkSelfSend
where
    Self: Send;

fn main() {}
