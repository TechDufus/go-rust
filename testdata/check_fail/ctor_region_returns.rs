// Tuple-struct and enum-variant constructors returned as a type with one
// lifetime parameter: each argument must outlive the returned lifetime.
enum Ast<'a> {
    Num(usize),
    Add(&'a Ast<'a>, &'a Ast<'a>),
}
struct W<'a>(&'a u8, u8);
fn bad1<'a, 'b>(x: &'a Ast<'a>, y: &'b Ast<'b>) -> Ast<'a> {
    Ast::Add(x, y)
}
fn bad2<'a, 'b>(x: &'a u8) -> W<'b> {
    W(x, 1)
}
// fine: matching lifetimes, longer ones, no borrowed fields
fn ok1<'a>(x: &'a Ast<'a>, y: &'a Ast<'a>) -> Ast<'a> {
    Ast::Add(x, y)
}
fn ok2<'a: 'b, 'b>(x: &'a u8) -> W<'b> {
    W(x, 2)
}
fn ok3<'a>(n: usize) -> Ast<'a> {
    Ast::Num(n)
}
fn ok4(x: &'static u8) -> W<'static> {
    W(x, 3)
}
fn main() {}
