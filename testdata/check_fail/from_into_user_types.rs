// A value converts into a user type T through `impl From<S> for T`, a
// user `impl Into<T> for S`, or because it is a T: other sources are E0277
// at `.into()`, at `T::from` and at an `impl Into<T>` argument.
struct Foo;
struct Bar;
impl From<&Foo> for Bar {
    fn from(_: &Foo) -> Bar {
        Bar
    }
}
struct Target;
impl From<usize> for Target {
    fn from(_: usize) -> Self {
        Target
    }
}
struct Tuple;
impl From<(u8,)> for Tuple {
    fn from(_: (u8,)) -> Self {
        Tuple
    }
}
fn into_tuple(_x: impl Into<Tuple>) {}
fn main() {
    let foo = Foo;
    let _b: Bar = foo.into();
    let a = &3;
    let _t: Target = a.into();
    let _ = Target::from(1u8);
    into_tuple(42_u8);
    // fine: the impls' sources, a T itself, a user Into, a generic From
    let _: Bar = (&foo).into();
    let _: Target = 3.into();
    let _ = Target::from(2);
    into_tuple((1u8,));
    let _: Bar = Bar.into();
    let _: Bar = Other.into();
    let _: Gen = 1u8.into();
}
struct Other;
impl Into<Bar> for Other {
    fn into(self) -> Bar {
        Bar
    }
}
struct Gen;
impl<T: Copy> From<T> for Gen {
    fn from(_: T) -> Gen {
        Gen
    }
}
