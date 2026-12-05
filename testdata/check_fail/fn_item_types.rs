// Every function (and tuple-struct or variant constructor) has its own fn
// item type: two different ones are a mismatch, except where branches,
// array elements or a fn pointer annotation make them a common fn pointer.
fn foo(_: u8) {}
fn bar(_: u8) {}
fn eq<T>(_: T, _: T) {}
fn gen_a<T>(_: T) {}
fn gen_b<T>(_: T) {}
struct W(u8);
struct V(u8);
fn errors() {
    eq(foo, bar);
    eq(gen_a::<u8>, gen_b::<u8>);
    let mut f = foo;
    f = bar;
    f(1);
    eq(W, V);
}
// fine
fn infer_array<T>(_: [T; 2]) {}
fn apply(f: fn(u8)) {
    f(1)
}
fn main() {
    errors();
    let c = true;
    let f = if c { foo } else { bar };
    f(1);
    let a = [foo, bar];
    a[0](2);
    let _: [_; 2] = [foo, bar];
    infer_array([foo, bar]);
    let v = vec![foo, bar];
    v[1](3);
    let g: fn(u8) = foo;
    let g2: fn(u8) = bar;
    eq(g, g2);
    eq(foo as fn(u8), bar);
    apply(foo);
    apply(bar);
    let m = match 1 {
        0 => foo,
        _ => bar,
    };
    m(4);
    let mut h: fn(u8) = foo;
    h = bar;
    h(5);
    eq(foo, foo);
    let fs: Vec<fn(u8)> = vec![foo, bar];
    fs[0](6);
}
// A closure or fn item is not a type parameter of the enclosing function.
fn boxed<F: Fn()>() {
    let _: Box<F> = Box::new(|| ());
}
fn item<F: Fn(u8)>() -> F {
    foo
}
// fine: values of the parameter's own type, also through Fn-bounded calls
fn subslice<F>(v: F) -> F
where
    F: FnOnce(),
{
    v
}
fn both<F>(v: F) -> F
where
    F: FnOnce(),
{
    subslice(subslice(v))
}
