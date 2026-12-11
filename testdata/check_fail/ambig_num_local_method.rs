// E0689: a local bound to an unsuffixed literal is still `{integer}` /
// `{float}` when its first use is an inherent numeric method call. A use
// that fixes the type first (annotation, typed binding, typed operand) is
// fine, as are methods every type has (`clone`).
fn first_use_is_method() {
    let b = 5;
    let _ = b.checked_add(1);
}

fn float_local() {
    let f = 2.0;
    let _ = f.sqrt();
}

fn negative_literal() {
    let n = -5;
    let _ = n.abs();
}

fn typed_later() {
    let b = 5;
    let _ = b.pow(2);
    let c: u8 = b;
    let _ = c;
}

fn typed_first() {
    let b = 5;
    let c: u8 = b;
    let _ = b.pow(2);
    let _ = c;
}

fn annotated() {
    let b: u32 = 5;
    let _ = b.pow(2);
}

fn suffixed() {
    let b = 5u16;
    let _ = b.count_ones();
}

fn generic_method() {
    let b = 5;
    let _ = b.clone();
}

fn typed_operand() {
    let b = 5;
    let _ = (b + 1u8).pow(2);
}

fn main() {
    first_use_is_method();
    float_local();
    negative_literal();
    typed_later();
    typed_first();
    annotated();
    suffixed();
    generic_method();
    typed_operand();
}
