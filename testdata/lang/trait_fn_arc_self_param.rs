// A trait fn with no self receiver but an `Arc<Self>` / `&Arc<Self>`
// parameter (tokio's util::wake::Wake) called as `Wake::wake(arc)`: Self
// comes from the Arc's pointee.
use std::sync::Arc;

trait Wake: Sized {
    fn wake(arc_self: Arc<Self>);
    fn wake_by_ref(arc_self: &Arc<Self>);
}

struct Handle(u32);

impl Wake for Handle {
    fn wake(arc_self: Arc<Self>) {
        println!("wake {} strong={}", arc_self.0, Arc::strong_count(&arc_self));
    }
    fn wake_by_ref(arc_self: &Arc<Self>) {
        println!("wake_by_ref {}", arc_self.0);
    }
}

fn go<T: Wake>(a: Arc<T>) {
    Wake::wake_by_ref(&a);
    Wake::wake(a);
}

fn main() {
    let h = Arc::new(Handle(3));
    let h2 = h.clone();
    go(h2);
    Wake::wake_by_ref(&h);
    <Handle as Wake>::wake(h);
}
