// Higher-ranked trait bounds (`implementation of X is not general enough`)
// and impossible higher-ranked lifetime bounds (`higher-ranked lifetime error`),
// together with valid look-alikes that must be accepted.

// 1. Static-only impl vs for<'a> bound, and conflating bound with outer lifetime.
trait Foo<X> {}
struct AnyInt;
impl<'a> Foo<&'a i32> for AnyInt {}
struct StaticInt;
impl Foo<&'static i32> for StaticInt {}
impl<'a> Foo<&'a i32> for &'a u32 {}

fn want_hrtb<T: for<'a> Foo<&'a i32>>() {}

fn test_static_and_outer<'a>() {
    want_hrtb::<AnyInt>(); // OK
    want_hrtb::<StaticInt>(); // ERROR: not general enough
    want_hrtb::<&'a u32>(); // ERROR: not general enough
}

// 2. Conflating two distinct bound lifetimes for<'a, 'b>.
trait Pair<X> {}
struct P;
impl<'a> Pair<(&'a i32, &'a i32)> for P {}

fn want_pair1<T: for<'a> Pair<(&'a i32, &'a i32)>>() {}
fn want_pair2<T: for<'a, 'b> Pair<(&'a i32, &'b i32)>>() {}

fn test_conflate() {
    want_pair1::<P>(); // OK
    want_pair2::<P>(); // ERROR: not general enough
}

// 3. Impl constraining bound lifetime `'b: 'a` on outer lifetime `'a`.
trait Out<'a> {}
struct Holder<'a>(&'a u32);
impl<'a, 'b: 'a> Out<'b> for Holder<'a> {}

trait OutRev<'a> {}
struct RevHolder<'a>(&'a u32);
impl<'a: 'b, 'b> OutRev<'b> for RevHolder<'a> {}

fn want_out<T: for<'b> Out<'b>>() {}
fn want_out_rev<T: for<'b> OutRev<'b>>() {}

fn test_outlives_bound<'a>() {
    want_out_rev::<RevHolder<'static>>(); // OK: 'static: 'b for all 'b
    want_out::<Holder<'a>>(); // ERROR: not general enough
}

// 4. Blanket impl forwarding HRTB (`DeserializeOwned` pattern).
trait Deser<'de> {}
trait DeserOwned: for<'de> Deser<'de> {}
impl<T: for<'de> Deser<'de>> DeserOwned for T {}
impl<'de: 'a, 'a> Deser<'de> for &'a str {}

fn assert_deser_owned<T: DeserOwned>() {}

fn test_blanket() {
    assert_deser_owned::<&'static str>(); // ERROR: not general enough
}

// 5. Higher-ranked vs non-higher-ranked fn pointers in trait impls.
trait FnGeneric {
    const C: bool = true;
}
impl<A> FnGeneric for fn(A) {}
fn req_fn_gen<T: FnGeneric>() {}

trait HR {}
impl HR for fn(&()) {}
fn req_hr<T: HR>(_: T) {}

trait NotHR {}
impl<'a> NotHR for fn(&'a ()) {}
fn req_not_hr<T: NotHR>(_: T) {}

fn dummy(_: &()) {}

fn test_fn_ptrs<'a>() {
    req_fn_gen::<fn(i32)>(); // OK
    req_fn_gen::<fn(&'a i32)>(); // OK
    req_fn_gen::<fn(&'static i32)>(); // OK
    req_fn_gen::<fn(&i32)>(); // ERROR: not general enough
    let _ = <fn(&u8) as FnGeneric>::C; // ERROR: not general enough

    let non_hr: fn(&'a ()) = dummy;
    let hr: fn(&()) = dummy;
    req_hr(hr); // OK
    req_not_hr(non_hr); // OK
    req_hr(non_hr); // ERROR: not general enough
    req_not_hr(hr); // ERROR: not general enough
}

// 6. Higher-ranked fn pointer inside trait type arg.
trait Wrap<T> {}
impl<'a> Wrap<fn(&'a u32)> for () {}
fn want_wrap<T: Wrap<for<'b> fn(&'b u32)>>() {}

fn test_wrap() {
    want_wrap::<()>(); // ERROR: not general enough
}

// 7. GAT for<'b> bound failing in impl.
trait Lengthen<T> {}
impl<'a> Lengthen<&'a str> for &'a str {}
trait Gat {
    type Assoc<'a>: for<'b> Lengthen<Self::Assoc<'b>>;
}
impl Gat for () {
    type Assoc<'a> = &'a str; // ERROR: not general enough
}

// 8. FnMut(&String) -> T called with fn(&String) -> &String.
fn assert_all<F: FnMut(&String) -> T, T>(_: F) {}
fn id_str(x: &String) -> &String {
    x
}
fn test_fn_ret() {
    assert_all::<_, &String>(id_str); // ERROR: not general enough
}

// 9. Opaque return `impl for<'a> MyTrait<&'a str>` returning generic `bar()`.
trait MyTrait<T> {}
struct M;
impl<T> MyTrait<T> for M {}
fn make_my<Input>() -> impl MyTrait<Input> {
    M
}
fn test_opaque() -> impl for<'a> MyTrait<&'a str> {
    make_my() // ERROR: not general enough
}

// 10. Impossible higher-ranked outlives bounds & valid look-alikes.
fn ok_self_outlives()
where
    for<'a> &'a (): 'a,
{
    let _ = || {};
}

fn ok_proj_static<V: 'static>(v: &V)
where
    for<'a> &'a V: IntoIterator,
    for<'a> <&'a V as IntoIterator>::Item: 'static,
{
    let _ = v.into_iter().map(|x| x);
}

trait Elided {}
struct ElidedWrap<'a>(&'a u32);
impl Elided for ElidedWrap<'_> {}
fn ok_elided_impl()
where
    for<'a> ElidedWrap<'a>: Elided,
{
}

fn bad_hr_outlives<'a>(_: &'a u32)
where
    for<'b> &'b (): 'a,
{
}

fn bad_hr_with_closure()
where
    for<'a> &'a (): 'static,
{
    || {}; // ERROR: higher-ranked lifetime error
}

fn main() {
    ok_self_outlives();
    ok_elided_impl();
    bad_hr_outlives(&10); // ERROR: higher-ranked lifetime error
}
