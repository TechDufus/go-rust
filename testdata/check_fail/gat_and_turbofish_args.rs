// 1. GAT argument counts in projections (`Self::A`, `<T as Tr>::A`, `<Self>::A`),
//    associated-type bindings (`T: Tr<A = ...>`), and struct paths (`T::A::<u8> {}`).
trait GatLife {
    type Assoc<'a>
    where
        Self: 'a;

    fn ok(&self) -> Self::Assoc<'_>;
    fn missing_lt(&self) -> Self::Assoc;
}

trait GatTy {
    type Wrapped<A>;
}

fn bad_gat_bound_ty<W>()
where
    W: GatTy<Wrapped = W>,
{
}

fn ok_gat_bound_ty<W>()
where
    W: GatTy<Wrapped<i32> = W>,
{
}

trait GatMixed {
    type Assoc<'a, const N: usize>;
}

fn bad_gat_qself<T: GatMixed>() {
    let _: <T as GatMixed>::Assoc<3>;
}

fn ok_gat_qself<T: GatMixed>() {
    let _: <T as GatMixed>::Assoc<'_, 3>;
}

trait PlainAssoc {
    type A;
}

fn bad_struct_assoc_args<T: PlainAssoc<A = S>>() {
    let _ = T::A::<u8> {};
}

// 2. Trait-qualified method turbofish, UFCS QTrait missing args & method turbofish,
//    untyped integer method turbofish, and early-bound method lifetime turbofish.
trait A<T> {
    fn foo() {}
}

struct S;
impl<T> A<T> for S {}

trait IntoCow<'a, B: ?Sized> {
    fn into_cow(self);
}
impl<'a> IntoCow<'a, str> for String {
    fn into_cow(self) {}
}

trait IntTrait<T> {
    fn bar(&self, _: T);
}
impl IntTrait<i32> for i32 {
    fn bar(&self, _: i32) {}
}

impl S {
    fn early<'a, 'b>(self) -> (&'a u8, &'b u8) {
        loop {}
    }
    fn late_early<'a, 'b>(self, _: &'a u8) -> &'b u8 {
        loop {}
    }
}

fn turbofish_cases() {
    A::<S>::foo::<S>();
    <String as IntoCow>::into_cow(String::new());
    <String as IntoCow>::into_cow::<str>(String::new());
    1.bar::<i32>(0);
    S.early::<'static>();
    S.early::<'static, 'static, 'static>();

    // Valid look-alikes.
    A::<S>::foo();
    <String as IntoCow<'_, str>>::into_cow(String::new());
    1.bar(0);
    S.early();
    S.early::<'static, 'static>();
    let x = 1u8;
    S.late_early::<'static>(&x);
}

// 3. `dyn Fn` missing generic args & parenthesized args on non-Fn struct.
struct Boxed<T>(T);

fn bad_paren_on_struct(_: Box<Boxed()>) {}
fn ok_dyn_fn(_: &dyn Fn(u32) -> u32) {}

fn main() {}
