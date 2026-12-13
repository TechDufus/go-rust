// `&RawWakerVTable::new(clone::<W>, ..)` returned as `&'static` from a generic
// fn is promoted (tokio's util::wake::waker_vtable), and `&ManuallyDrop<Arc<W>>`
// deref-coerces to `&Arc<W>`.
use std::sync::Arc;
use std::task::{RawWaker, RawWakerVTable, Waker};

trait Wake: Send + Sync + Sized + 'static {
    fn wake_by_ref(arc_self: &Arc<Self>);
}

struct Handle(u32);

impl Wake for Handle {
    fn wake_by_ref(arc_self: &Arc<Self>) {
        println!("wake {} strong={}", arc_self.0, Arc::strong_count(arc_self));
    }
}

fn waker_vtable<W: Wake>() -> &'static RawWakerVTable {
    &RawWakerVTable::new(clone_arc_raw::<W>, wake_arc_raw::<W>, wake_by_ref_arc_raw::<W>, drop_arc_raw::<W>)
}

unsafe fn clone_arc_raw<W: Wake>(data: *const ()) -> RawWaker {
    Arc::<W>::increment_strong_count(data as *const W);
    RawWaker::new(data, waker_vtable::<W>())
}

unsafe fn wake_arc_raw<W: Wake>(data: *const ()) {
    let arc: Arc<W> = Arc::from_raw(data as *const W);
    Wake::wake_by_ref(&arc);
}

unsafe fn wake_by_ref_arc_raw<W: Wake>(data: *const ()) {
    let arc = std::mem::ManuallyDrop::new(Arc::<W>::from_raw(data.cast()));
    Wake::wake_by_ref(&arc);
}

unsafe fn drop_arc_raw<W: Wake>(data: *const ()) {
    drop(Arc::<W>::from_raw(data.cast()));
}

fn make(h: &Arc<Handle>) -> Waker {
    let ptr = Arc::into_raw(h.clone()) as *const ();
    unsafe { Waker::from_raw(RawWaker::new(ptr, waker_vtable::<Handle>())) }
}

fn main() {
    let h = Arc::new(Handle(7));
    let w = make(&h);
    let w2 = w.clone();
    w2.wake_by_ref();
    println!("strong={}", Arc::strong_count(&h));
    drop(w2);
    w.wake();
    println!("strong={}", Arc::strong_count(&h));
}
