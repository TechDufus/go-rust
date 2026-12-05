//~ E0277
trait SomeTrait {}
impl SomeTrait for String {}
fn takes<T: SomeTrait>(_: T) {}
struct Bar;
trait TraitA {
    fn a(&self) {}
}
struct S;
impl TraitA for S {}
struct B;
impl B {
    fn gimme<T: TraitA>(&self, _: T) {}
}
fn main() {
    let string = String::new();
    takes(&string);
    let x: Option<Bar> = None;
    let _arr: [Option<Bar>; 2] = [x; 2];
    B.gimme(5);
    fine();
}
// fine: the bound holds for each of these
trait ForRef {}
impl ForRef for &str {}
fn by_ref<T: ForRef>(_: T) {}
trait Floaty {}
impl Floaty for f64 {}
fn floaty<T: Floaty>(_: T) {}
fn fine() {
    takes(String::new());
    B.gimme(S);
    by_ref("x");
    floaty(1.5);
    let y: Option<u8> = None;
    let _ok: [Option<u8>; 2] = [y; 2];
    let _t: [(u8, Option<char>); 2] = [(1, None); 2];
}
