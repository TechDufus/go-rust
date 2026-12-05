//~ E0597
static G: u32 = 1;
fn main() {
    let x = 22_u32;
    let _y: &u32 = (&x) as &'static u32; // E0597
    let _z: &'static u32 = &x; // E0597
    let _ok: &'static u32 = &G; // fine: a static
    let _lit: &'static u32 = &5; // fine: promoted
    let _w: &u32 = &x; // fine
}
