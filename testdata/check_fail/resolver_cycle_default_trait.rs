// rustc's resolver cycle (rust#151358): a crate declaring a module-level
// trait named `Default` and calling a std constructor with private fields in
// a block that also invokes a macro aborts with E0391 alone (no span, so the
// .errors file is empty and only the rejection itself is checked). Without
// the macro in that block it is the plain E0423 of std_private_tuple_ctor.rs.
mod a {
    pub trait Default {}
}
use std::num::NonZero;

fn main() {
    {
        NonZero(1);
    }
    let _v = vec![1];
    let _n = NonZero(2);
    todo!();
}
