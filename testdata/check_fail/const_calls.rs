//~ E0015
fn plain() -> u32 { 1 }
const fn good() -> u32 { 2 }
struct S;
impl S {
    fn m(&self) -> u32 { 3 }
    const fn cm(&self) -> u32 { 4 }
    fn assoc() -> u32 { 5 }
}
const A: u32 = plain();
const B: u32 = good();
static C: u32 = plain();
const D: u32 = S.m();
const E: u32 = S.cm();
const F: u32 = S::assoc();
const fn inner() -> u32 {
    plain()
}
const fn ok_inner() -> u32 {
    good() + S.cm()
}
enum En {
    X = plain() as isize,
}
fn main() {
    let _b = [0u8; good() as usize];
    let _c = const { plain() };
    let _d = plain();
}
thread_local! {
    // fine: thread_local! initializers run lazily
    static T: u32 = plain();
}
