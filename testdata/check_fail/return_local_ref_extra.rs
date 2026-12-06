// E0515 (and E0713 for Drop fields): returning values referencing local
// variables, by-value parameters, or non-promoted temporaries across locals,
// calls, methods, closures, patterns, trait objects, `?`, and `for ref`.
#![allow(dead_code, unused_variables)]

use std::borrow::Cow;
use std::collections::HashMap;
use std::future::Future;
use std::hash::Hash;

fn id<T>(x: T) -> T { x }

struct Foo(isize);
struct PlainUnit;
struct DropUnit;
impl Drop for DropUnit {
    fn drop(&mut self) {}
}
enum EnumDrop {
    A,
    B(DropUnit),
}
struct DropWrap {
    inner: String,
}
impl Drop for DropWrap {
    fn drop(&mut self) {}
}

struct Point {
    x: isize,
}
fn x_coord<'r>(p: &'r Point) -> &'r isize { &p.x }
fn gimme(x: &(u32,)) -> &u32 { &x.0 }

trait DynTr {
    fn borrowed<'a>(&'a self) -> &'a ();
    fn returns_static(&self) -> &'static ();
}

trait A {}
struct B<'a>(&'a (dyn A + 'a));
trait X {}
impl<'a> X for B<'a> {}

struct Holder<'r> {
    p: &'r (dyn A + 'r),
}
fn make_holder(p: &dyn A) -> Holder { Holder { p } }

struct Wrap<'a>(&'a ());
trait HasAssoc {
    type Assoc;
    fn get(self) -> Self::Assoc;
}
impl<'a> HasAssoc for Wrap<'a> {
    type Assoc = &'a u32;
    fn get(self) -> Self::Assoc {
        let local = 42;
        &local
    }
}

trait OtherTrait<'a> {}
impl<'a> OtherTrait<'a> for &'a () {}
trait MyTrait {
    fn use_self(&self) -> &() { panic!() }
}
impl MyTrait for Box<dyn A> {
    fn use_self(&self) -> &() { panic!() }
}

fn with<R, F: FnOnce(Box<isize>) -> R>(f: F) -> R { f(Box::new(3)) }
fn write_args<'a, F: FnOnce() -> std::fmt::Arguments<'a> + 'a>(_: F) {}

// --- Errors ---

fn tuple_borrow<'a, 'b>(x: i32) -> (&'a i32, &'b i32) {
    let y = &x;
    (y, y)
}

fn clone_ref_param<'a, T>(x: T) -> &'a T {
    (&x).clone()
}

fn borrow_from_temp_pat<'a>() -> &'a isize {
    let &Foo(ref x) = &id(Foo(3));
    x
}

fn ref_mut_lit() -> &'static mut u32 {
    let ref mut x = 123;
    x
}

fn drop_unit_temp<'a>() -> &'a DropUnit {
    let t = &DropUnit;
    t
}

fn id_unit_temp<'a>() -> &'a PlainUnit {
    let t = &id(PlainUnit);
    t
}

fn call_temp_arg<'a>() -> &'a u32 {
    let v = 22;
    gimme(&(v,))
}

fn box_call_local<'a>(p: Box<Point>) -> &'a isize {
    let xc = x_coord(&*p);
    xc
}

fn close_obj(v: Box<dyn A + 'static>) -> Box<dyn X + 'static> {
    Box::new(B(&*v)) as Box<dyn X>
}

fn elided_struct_ret<'a>(b: Box<dyn A + 'static>) -> Holder<'a> {
    let bb = &*b;
    make_holder(bb)
}

fn slice_pat_loan<'a>() -> &'a [isize] {
    let vec = vec![1, 2, 3, 4];
    let vec: &[isize] = &vec;
    let tail = match vec {
        &[_, ref tail @ ..] => tail,
        _ => panic!(),
    };
    tail
}

fn ref_in_param(ref x: Box<isize>) -> &'static isize {
    x
}

fn ref_in_closure_param() -> &'static isize {
    with(|ref x| x)
}

fn box_dyn_method(x: Box<dyn DynTr>) -> &'static () {
    x.borrowed()
}

fn impl_trait_with_lt<'a>(val: Box<dyn A>) -> impl OtherTrait<'a> {
    val.use_self()
}

fn collect_borrowed<'a>() -> Vec<&'a str> {
    let raw: Vec<String> = vec!["a".to_string()];
    raw.iter().map(|l| l.trim()).collect()
}

fn closure_lazy_iter() {
    let _ = vec![vec![0, 1]]
        .into_iter()
        .map(|y| y.iter().map(|x| x + 1))
        .collect::<Vec<_>>();
}

fn map_ref_to_ref(v: Vec<&str>) {
    let _ = v.into_iter().map(|x| (x, &x)).collect::<Vec<_>>();
}

fn try_return_borrow<'a>() -> Result<(), &'a str> {
    let s = String::new();
    let b = &s[..];
    Err(b)?;
    Ok(())
}

fn for_ref_map<I, F, T>(xs: &mut I, f: F) -> HashMap<T, Vec<&I::Item>>
where
    I: Iterator,
    F: Fn(&I::Item) -> T,
    T: Eq + Hash,
{
    let mut result = HashMap::new();
    for ref x in xs {
        let key = f(x);
        result.entry(key).or_insert(Vec::new()).push(x);
    }
    result
}

fn cow_closure_borrow() {
    let _ = || {
        let s = "hello".to_owned();
        let cow = Cow::from(&s);
        cow.to_owned()
    };
}

fn format_args_temp() {
    write_args(|| format_args!("{}", String::from("hi")));
}

fn async_closure_call() -> Box<dyn Future<Output = u32>> {
    let x = 0u32;
    Box::new((async || x)())
}

fn drop_field_e0713() -> &'static str {
    let local = DropWrap { inner: String::new() };
    &local.inner
}

// --- Valid look-alikes ---

fn ok_raw_ptr() -> *const i32 {
    let x = 1;
    &x
}

fn ok_raw_ptr_tuple() -> (*const i32, i32) {
    let x = 1;
    (&x as *const i32, 0)
}

fn ok_box_raw_ptr() -> Box<*const i32> {
    let x = 1;
    Box::new(&x)
}

fn ok_closure_raw_ptr() {
    let _: fn(i32) -> *const i32 = |x| &x;
}

fn ok_promoted_ref_lit() -> &'static i32 {
    let ref x = 42;
    x
}

fn ok_promoted_plain_unit() -> &'static PlainUnit {
    let x = &PlainUnit;
    x
}

fn ok_promoted_enum_unit_var() -> &'static EnumDrop {
    let x = &EnumDrop::A;
    x
}

fn ok_deref_coerce<'a>(x: &'a String) -> &'a str {
    &x
}

fn ok_ref_param_ref(ref x: &i32) -> &i32 { x }

fn ok_ref_param_box_ref(ref x: Box<&'static i32>) -> &'static i32 { x }

fn ok_box_ref_let<'a>(v: Box<&'a i32>) -> &'a i32 {
    let r = &*v;
    r
}

fn ok_for_ref_through_slice<'a>(v: &'a [usize]) -> &'a usize {
    for &ref x in v {
        return x;
    }
    unreachable!()
}

fn ok_iter_collect_owned(v: Vec<String>) -> Vec<usize> {
    v.iter().map(|s| s.len()).collect()
}

fn ok_iter_collect_static(v: Vec<String>) -> Vec<&'static str> {
    v.iter().map(|_| "hi").collect()
}

fn ok_iter_collect_ref_elems(v: Vec<&'static str>) -> Vec<&'static str> {
    v.iter().map(|s| s.trim()).collect()
}

fn ok_closure_collect_owned() {
    let _ = vec![vec![0, 1]]
        .into_iter()
        .map(|y| y.iter().copied().collect::<Vec<_>>())
        .collect::<Vec<_>>();
}

fn ok_try_from_owned() -> Result<(), String> {
    let s = String::new();
    let b = &s[..];
    Err(b)?;
    Ok(())
}

fn ok_cow_static_and_into_owned() {
    let _ = || {
        let s = "hi";
        let cow = Cow::from(s);
        cow.to_owned()
    };
    let _ = || {
        let s = "hi".to_owned();
        let cow = Cow::from(&s);
        cow.into_owned()
    };
}

fn ok_box_dyn_static(x: Box<dyn DynTr>) -> &'static () {
    x.returns_static()
}

fn ok_async_closure_no_cap() -> Box<dyn Future<Output = u32>> {
    Box::new((async || 0u32)())
}

fn ok_clone_owned<T: Clone>(x: T) -> T {
    (&x).clone()
}

fn main() {}
