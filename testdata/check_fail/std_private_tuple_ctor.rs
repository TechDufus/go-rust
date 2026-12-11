// E0423: a std tuple struct whose fields are private (NonZero, Ipv4Addr,
// task::Ready) cannot be built with its constructor outside std. Public-field
// ones (Wrapping, Reverse) and the `new` functions stay accepted.
use std::cmp::Reverse;
use std::net::Ipv4Addr;
use std::num::{NonZero, Wrapping};

fn main() {
    let _a = NonZero(1u8);
    let _b = NonZero::<u32>(2);
    let _c = std::net::Ipv4Addr([127, 0, 0, 1]);
    let _ok1 = NonZero::new(3u8);
    let _ok2 = Wrapping(4u8);
    let _ok3 = Reverse(5);
    let _ok4 = Ipv4Addr::new(127, 0, 0, 1);
}
