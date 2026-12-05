//~ E0603 E0423 E0532
mod m {
    pub struct Priv(u8);
    pub struct Half(pub u8, u8);
    pub struct Open(pub u8);
    pub fn make() -> Priv { Priv(1) }
    pub fn half() -> Half { Half(1, 2) }
    pub mod inner {
        pub fn ok() -> super::Priv { super::Priv(3) }
    }
}
use m::Priv;
fn main() {
    let _ = m::Priv(1);
    let _ = Priv(2);
    let m::Priv(_) = m::make();
    let _ = m::Half(1, 2);
    let m::Half(..) = m::half();
    let _ = m::Open(1);
    let m::Open(_) = m::Open(2);
    let _ = m::inner::ok();
    let _f = m::Priv;
    let Priv(_) = m::make();
}
