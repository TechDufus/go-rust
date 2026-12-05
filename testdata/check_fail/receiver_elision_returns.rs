// Methods whose receiver holds a reference to Self (also typed: `self: &S`,
// `Box<&S>`, `Pin<&S>`; also async) return data of the receiver lifetime:
// returning another parameter's reference is a region error.
use std::pin::Pin;
struct S { v: u32 }
impl S {
    fn a(self: Pin<&S>, f: &u32) -> &u32 {
        f
    }
    fn b(self: &S, f: &u32) -> &u32 {
        f
    }
    fn c(self: Box<&S>, f: &u32) -> &u32 {
        f
    }
    async fn d(&self, f: &u32) -> &u32 {
        f
    }
    // fine: returning data of self, or of a parameter whose lifetime is named
    fn ok1(self: Pin<&S>, _f: &u32) -> &u32 {
        &self.get_ref().v
    }
    fn ok2<'a>(self: &S, f: &'a u32) -> &'a u32 {
        f
    }
    async fn ok3(&self, _f: &u32) -> &u32 {
        &self.v
    }
    fn ok4(self: Box<Self>, f: &u32) -> &u32 {
        f
    }
    fn ok5(self: &Self) -> &u32 {
        &self.v
    }
}
fn main() {}
