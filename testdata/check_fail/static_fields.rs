//~ E0597
// Borrows of locals given to fields declared `&'static T` (struct
// literals, tuple structs and variants).
struct Foo { x: &'static u32 }
struct T(&'static str, u8);
enum E { V(&'static [u8]) }
static S: u32 = 1;
const C: u32 = 2;
fn foo() {
    let a = 3;
    let _foo = Foo { x: &a };
    let s = String::from("x");
    let _t = T(&s, 1);
    let v = [1u8];
    let _e = E::V(&v);
    // fine: statics, constants, promoted literals, 'static locals
    let r: &'static u32 = &5;
    let _ = (Foo { x: &S }, Foo { x: &C }, Foo { x: r }, T("lit", 1), E::V(&[1, 2]));
}
fn main() { foo(); }
