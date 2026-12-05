//~ E0515
// References returned to by-value parameters and to temporaries rustc does
// not promote (calls, `&mut` of an rvalue, literals built from locals).
struct Test<'a> { s: &'a String }
struct Own { s: String }
enum Ast { Num(i32) }
fn id(x: i32) -> i32 { x }
fn param(x: i32) -> &'static i32 { &x }
fn param_ref<'a>(x: String) -> &'a str { &x }
fn mut_lit() -> &'static mut i32 { &mut 4 }
fn call() -> &'static i32 { &id(3) }
fn arr(x: i32) -> &'static [i32] { &[x] }
fn variant(x: i32) -> &'static Ast { return &Ast::Num(id(x)); }
impl Own {
    fn test(&self) -> &Test<'_> { &Test { s: &self.s } }
    // fine
    fn field(&self) -> &String { &self.s }
}
// fine: promoted constants and literals, borrows through reference parameters
const C: i32 = 3;
fn lit() -> &'static i32 { &5 }
fn konst() -> &'static i32 { &C }
fn lit_arr() -> &'static [i32] { &[1, 2, 3] }
fn empty_mut() -> &'static mut [i32] { &mut [] }
fn tup() -> &'static (i32, &'static str) { &(1, "a") }
fn ctor() -> &'static Option<i32> { &Some(1) }
fn through(x: &Vec<i32>) -> &i32 { &x[0] }
fn through_box(b: &Box<i32>) -> &i32 { &**b }
fn main() {
    let _ = (param(1), param_ref(String::new()), mut_lit(), call(), arr(1), variant(1));
    let o = Own { s: String::new() };
    let _ = (o.test(), o.field(), lit(), konst(), lit_arr(), empty_mut(), tup(), ctor());
    let _ = (through(&vec![1]), through_box(&Box::new(1)));
}
