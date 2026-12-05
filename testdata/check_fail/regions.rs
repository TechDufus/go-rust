//~ E0621 noncode:8
fn ret_named<'a, 'b>(_x: &'a u8, y: &'b u8) -> &'a u8 { y }
fn ret_anon_to_named<'a>(_x: &'a u8, y: &u8) -> &'a u8 { y }
fn ret_static<'a>(x: &'a u8) -> &'static u8 { x }
fn ret_ok<'a, 'b: 'a>(_x: &'a u8, y: &'b u8) -> &'a u8 { y }
fn ret_implied<'a, 'b>(x: &'a &'b u8) -> &'a u8 { *x }
fn ret_deref<'a, 'b>(x: &'a &'b u8) -> &'b u8 { *x }
fn ret_deref_bad<'a, 'b>(x: &'a &'b u8) -> &'a &'a u8 { x }
fn ret_if<'a, 'b>(x: &'a u8, y: &'b u8) -> &'a u8 { if *x > 0 { x } else { y } }
fn push_anon(x: &mut Vec<&u8>, y: &u8) { x.push(y); }
fn push_named<'a, 'b>(x: &mut Vec<&'a u8>, y: &'b u8) { x.push(y); }
fn push_named_anon<'a>(x: &mut Vec<&'a u8>, y: &u8) { x.push(y); }
fn assign_anon(x: &mut &u8, y: &u8) { *x = y; }
struct S<'a> { r: &'a u8 }
impl<'a> S<'a> {
    fn get(&self) -> &'a u8 { self.r }
    fn bad(&self, y: &u8) -> &u8 { y }
    fn bad2<'b>(&'b self) -> &'a u8 { &self.r }
}
fn field_assign(s: &mut S, y: &u8) { s.r = y; }
fn main() {}
