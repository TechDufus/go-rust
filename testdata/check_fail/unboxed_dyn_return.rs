trait Tr {}
struct S;
impl Tr for S {}

// Unboxed `dyn Trait` return types report E0746 (not E0277).
fn ret_dyn() -> dyn Tr {
    loop {}
}

fn ret_paren_dyn() -> (dyn Tr) {
    loop {}
}

async fn ret_async_dyn() -> dyn Tr {
    loop {}
}

trait HasDefault {
    // Bodyless trait method: rustc accepts.
    fn no_body() -> dyn Tr;
    // Default method with body: E0746.
    fn with_body() -> dyn Tr {
        loop {}
    }
}

fn ret_closure_dyn() {
    let _ = || -> dyn Tr { loop {} };
}

// Type alias to dyn Trait and other unsized return types stay E0277.
type DynAlias = dyn Tr;
fn ret_alias() -> DynAlias {
    loop {}
}

fn ret_str() -> str {
    loop {}
}

// Valid look-alikes: boxed or borrowed dyn Trait, or impl Trait.
fn ok_box() -> Box<dyn Tr> {
    Box::new(S)
}

fn ok_ref(x: &dyn Tr) -> &dyn Tr {
    x
}

fn ok_impl() -> impl Tr {
    S
}

fn main() {}
