//~ noncode:8
// Returned values whose regions do not outlive the return type's: through
// covariant user ADTs, tuples, std containers and struct literals.
struct Direct<'a> { f: &'a isize }
fn take_direct<'a, 'b>(p: Direct<'a>) -> Direct<'b> { p }
fn refs<'a, 'b>(x: &'a u32, _y: &'b u32) -> &'b u32 { x }
fn tuple<'a, 'b>(x: &'a u32, y: &'b u32) -> (&'a u32, &'b u32) { (y, x) }
fn opt<'a, 'b>(x: Option<&'a u32>) -> Option<&'b u32> { x }
struct Wrap<'a> { r: &'a mut u8 }
fn new_wrap(bar: &mut u8) -> Wrap<'static> { Wrap { r: bar } }
struct Bar;
struct Foo<'a> { bar: &'a mut Bar }
impl Foo<'_> {
    fn new(bar: &mut Bar) -> Self {
        Foo { bar }
    }
}
struct W<'a> { r: &'a u8, n: u8 }
fn mk4<'a, 'b>(x: &'a u8) -> W<'b> { W { n: 3, r: x } }
// fine: outlives bounds, covariance into a shorter lifetime, matching literals
fn ok1<'a: 'b, 'b>(p: Direct<'a>) -> Direct<'b> { p }
fn ok2<'a, 'b>(x: &'a u32, _y: &'b u32) -> &'a u32 { x }
fn ok3<'b>(x: &'static u32) -> Option<&'b u32> { Some(x) }
fn ok4<'a, 'b>(x: &'a u32) -> &'b u32 where 'a: 'b { x }
fn mk<'a>(x: &'a u8) -> W<'a> { W { r: x, n: 1 } }
fn mk2<'a: 'b, 'b>(x: &'a u8) -> W<'b> { W { r: x, n: 1 } }
fn mk3(x: &u8) -> W<'_> { W { r: x, n: 2 } }
fn main() {}
