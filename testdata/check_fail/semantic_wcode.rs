use std::cell::RefCell;
use std::collections::HashMap;
use std::marker::PhantomData;
use std::ops::Deref;
use std::vec::IntoIter;
use std::vec::NotExisting;

// 1. Valid look-alikes for `@` bindings (non-Copy ref, Copy value).
struct NC;
#[derive(Copy, Clone)]
struct CopyS;

fn ok_at_bindings() {
    let ref a @ b = &NC;
    let _ = (a, b);
    let a @ b = CopyS;
    let _ = (a, b);
}

// 2. Lifetime / region E0521 and struct where-clause blanket-impl E0623.
fn static_indirect<'a, 'b>(t: &'a ()) -> &'static ()
where
    'a: 'b,
    'b: 'static,
{
    t
}

fn bad_static_escape(u: &()) {
    static_indirect(&u);
}

trait Obj {}
struct MyBox<T: ?Sized>(Box<T>);
fn take_static_mybox(_: &MyBox<dyn Obj>) {}
fn bad_mybox_escape<'a>(ss: &MyBox<dyn Obj + 'a>) {
    take_static_mybox(ss);
}

trait Convert<'a, 'b>: Sized {}
impl<'long: 'short, 'short, T> Convert<'long, 'short> for T {}
struct Foo<'a, 'b, T>(PhantomData<(&'a (), &'b (), T)>)
where
    T: Convert<'a, 'b>;

fn bad_struct_outlives<'a, 'b, T>(_x: Foo<'a, 'b, T>) {}
fn ok_struct_outlives<'a: 'b, 'b, T>(_x: Foo<'a, 'b, T>) {}
fn ok_hr_fnptr<'s, T>(_f: for<'a, 'b> fn(Foo<'a, 'b, T>, &'a T) -> &'b T) {}

// 3. Deref mut reborrow (E0499), inline-const equate (E0597), invariant Drop `&'a self` (E0597).
struct MyPtr<'a>(&'a mut usize);
impl<'a> Deref for MyPtr<'a> {
    type Target = usize;
    fn deref(&self) -> &usize {
        self.0
    }
}
trait Poke {
    fn poke(&self, s: &mut usize);
}
impl Poke for usize {
    fn poke(&self, s: &mut usize) {
        *s = 2;
    }
}
fn bad_deref_reborrow() {
    let s = &mut 1;
    MyPtr(s).poke(s);
}

struct InvRef<'a, T: ?Sized>(&'a T, PhantomData<&'a mut &'a T>);
impl<'a, T: ?Sized> InvRef<'a, T> {
    const fn new(r: &'a T) -> Self {
        InvRef(r, PhantomData)
    }
}
impl<'a> InvRef<'a, ()> {
    const NEW: Self = InvRef::new(&());
}
fn equate<T>(_x: T, _y: T) {}
fn bad_inline_const<'a>() {
    let y = ();
    equate(InvRef::new(&y), const { InvRef::<'a>::NEW });
}
fn ok_val_path_lt<'a>() {
    let _ = InvRef::<'a>::NEW;
}

struct InvDrop<'a>(RefCell<Vec<Box<dyn Obj + 'a>>>);
impl<'a> InvDrop<'a> {
    fn store(&'a self) {}
}
fn bad_self_dropck() {
    let s = InvDrop(RefCell::new(Vec::new()));
    s.store();
}
struct CovDyn<'a>(Vec<Box<dyn Obj + 'a>>);
impl<'a> CovDyn<'a> {
    fn store(&'a self) {}
}
struct InvNoDrop<'a>(RefCell<Vec<&'a u32>>);
impl<'a> InvNoDrop<'a> {
    fn store(&'a self) {}
}
fn ok_self_non_dropck() {
    let c = CovDyn(Vec::new());
    c.store();
    let n = InvNoDrop(RefCell::new(Vec::new()));
    n.store();
}

// 4. GAT `'_` (E0637/E0106), const-generic array length (E0308), `ptr::read` (E0308),
//    `&HashMap` vs `&Vec` (E0308), `!x` (E0282), `"x".as_ref()` (E0283), RPITIT bounded generic (E0283).
trait Doc {
    type Cursor<'a>;
}
struct DocImpl;
impl Doc for DocImpl {
    type Cursor<'a> = &'a ();
}
fn bad_gat_anon() -> impl Doc<Cursor<'_> = &'_ ()> {
    DocImpl
}

struct ArrWrap<const N: usize> {
    arr: [i32; N],
}
fn bad_const_arr_len() {
    let _ = ArrWrap::<2> { arr: [0, 0, 0] };
    let _ = ArrWrap::<2> { arr: [0, 0] };
}

fn bad_ptr_read() {
    let a = 0;
    unsafe { std::ptr::read(&a) }
}

fn take_vec(_: &Vec<u32>) {}
fn bad_hashmap_as_vec() {
    let mut m = HashMap::new();
    m.insert(1u8, 2u8);
    take_vec(&m);
}

fn mk<T>() -> T {
    loop {}
}
fn bad_unary_not() {
    let v = mk();
    let _ = !v;
}
fn ok_unary_not() {
    let v: bool = mk();
    let _ = !v;
}

fn bad_as_ref() {
    let _ = "x".as_ref();
}
fn ok_as_ref() {
    let _: &str = "x".as_ref();
    let _: Option<IntoIter<u8>> = None;
}

trait TypedClient {
    fn pub_typed<F>(&self) -> impl Sized
    where
        F: Clone;
}
impl TypedClient for () {
    fn pub_typed<F>(&self) -> impl Sized {}
}
fn bad_rpitit_bounded() {
    ().pub_typed();
    ().pub_typed::<i32>();
}

// 5. Recursive RPIT non-generic defining use (E0792) + valid look-alike.
fn wrap_rpit<T>(x: T) -> impl Sized {
    x
}
fn bad_rec_rpit<T>(x: T) -> impl Sized {
    return x;
    bad_rec_rpit(wrap_rpit(x))
}
fn ok_rpit<T>(x: T) -> impl Sized {
    x
}

fn main() {}
