// 1. E0621 for anonymous regions inside ADT params, tuple params, struct/tuple ctors,
//    mut-ref field/slice reborrows, and `dyn Trait` object lifetimes.
struct Wrap<'a>(&'a u8);

fn adt_param_ret<'a>(w: Wrap) -> Wrap<'a> {
    w
}

fn adt_param_push<'a>(w: Wrap, v: &mut Vec<Wrap<'a>>) {
    v.push(w);
}

fn tuple_param_ret<'a>((x, y): (&'a i32, &i32)) -> &'a i32 {
    if x > y { x } else { y }
}

// Generic struct with both lifetime and type parameter.
struct Thing<'a, Q: 'a> {
    x: &'a Q,
}

fn generic_struct_ctor<'a, T>(x: &T) -> Thing<'a, T> {
    Thing { x }
}

// Invariant mutable reference to ADT with elided inner lifetime.
struct Lexer<'a>(&'a str);
struct Parser<'a> {
    lexer: &'a mut Lexer<'a>,
}
impl<'a> Parser<'a> {
    fn new(lexer: &'a mut Lexer) -> Parser<'a> {
        Parser { lexer }
    }
}

// Chained field assignment + mutable slice reborrow `[..]`.
struct Buffer<'a> {
    buf: &'a mut [u8],
}
struct Outer<'a> {
    inner: Buffer<'a>,
}
fn mut_reborrow_slice<'a>(b: &mut Buffer<'a>) {
    b.buf = &mut b.buf[..];
}
fn mut_reborrow_nested<'a>(o: &mut Outer<'a>) {
    o.inner.buf = &mut o.inner.buf[..];
}

// 2. Trait object lifetime defaults (`&'r dyn Tr` -> `'r`, `Box<dyn Tr>` -> `'static`,
//    RFC 599 `T: 'a` bounds on ADT params).
trait Foo {}
struct BoxDyn<'a>(&'a (dyn Foo + 'a));

fn dyn_ctor_e0621<'a>(a: &dyn Foo) -> BoxDyn<'a> {
    BoxDyn(a)
}

struct Svc;
impl Svc {
    async fn async_dyn_e0621<'a>(&'a self, foo: &dyn Foo) -> &dyn Foo {
        foo
    }
}

struct NoBound<'a, T: ?Sized>(&'a T);
fn dyn_default_static<'a>(x: NoBound<'a, dyn Foo + 'a>) -> NoBound<'a, dyn Foo> {
    x
}

// 3. Valid look-alikes that must stay accepted.
struct RefWithBound<'a, T: 'a + ?Sized> {
    r: &'a T,
}
struct Container<'a> {
    t: RefWithBound<'a, dyn Foo>,
}
fn ok_rfc599<'a>(t: RefWithBound<'a, dyn Foo + 'a>, mut c: Container<'a>) {
    c.t = t;
}

fn ok_dyn_elision(x: &dyn Foo) -> &dyn Foo {
    x
}

fn ok_generic_struct<'a, T>(x: &'a T) -> Thing<'a, T> {
    Thing { x }
}

fn ok_tuple_param<'a>((x, y): (&'a i32, &'a i32)) -> &'a i32 {
    if x > y { x } else { y }
}

fn main() {}
