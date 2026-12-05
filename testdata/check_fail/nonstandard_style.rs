//~ noncode:17
#![deny(nonstandard_style)]
struct foo_bar { BadField: u8 }
enum my_enum { lower_variant, Fine }
trait my_trait { fn BadMethod(&self); }
type my_alias = u8;
const lower: u8 = 1;
static mut lowerStatic: u8 = 0;
mod BadMod {}
fn BadFn<t>(BadParam: u8) {}
struct Good;
impl my_trait for Good { fn BadMethod(&self) {} }
impl Good {
    const assoc_c: u8 = 2;
    fn InherentBad(&self) {}
}
fn main() {
    let BadLocal = 1;
    let _ = BadLocal;
    let x = Some(1);
    match x { None => {}, Some(Inner) => { let _ = Inner; } }
}
