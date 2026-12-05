//~ E0658
#[rustc_dummy]
fn internal() {}

auto trait Marker {}

trait Alias = Clone;

extern "C" {
    type Opaque;
}

struct S;
impl S {
    type Assoc = u8;
}

type Hidden = impl Copy;

fn never_arg(_x: Option<!>) {}

fn diverge() -> ! {
    loop {}
}

#[repr(simd)]
struct V([f32; 4]);

#[cfg(FALSE)]
auto trait StrippedIsFine {}

fn main() {
    let _ = diverge as fn() -> !;
}
