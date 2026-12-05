//~ E0277
// Defaults that break their parameter's bound, and qualified paths naming
// a trait the self type lacks (reported at the self type after the `<`).
trait Foo { fn foo() {} }
impl Foo for u8 {}
trait Gen<T> { fn test() {} }
impl Gen<u8> for u16 {}
struct S;
trait TraitBound<T: Copy = String> {}
struct WhereClause<T = String>(T) where T: Copy;
struct Inline<T: Clone = S>(T);
// fine: defaults meeting the bound, bounds naming other parameters,
// defaults naming other parameters
trait Pair<T> {}
struct Good<T: Copy = u8>(T);
struct Other<U, V = i32>(U, V) where V: Pair<U>;
struct Dependent<T, U = T>(T, U) where U: Copy;
fn main() {
    <[(); 0] as Foo>::foo();
    <S as Foo>::foo();
    <() as Gen<u8>>::test();
    // fine: implemented, generic
    <u8 as Foo>::foo();
    <u16 as Gen<u8>>::test();
}
fn generic<T: Foo>() { <T as Foo>::foo(); }
