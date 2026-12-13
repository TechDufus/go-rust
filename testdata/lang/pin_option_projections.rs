// Pin<&mut Option<T>>: Pin's own as_mut / set / get_mut win over Option's
// (tokio's Sleep), and as_pin_mut / as_pin_ref project the payload.
use std::pin::Pin;

#[derive(Debug)]
struct Timer {
    ticks: u32,
}

impl Timer {
    fn tick(self: Pin<&mut Self>) -> u32 {
        let t = self.get_mut();
        t.ticks += 1;
        t.ticks
    }
}

fn poll(mut slot: Pin<&mut Option<Timer>>) -> Option<u32> {
    match slot.as_mut().as_pin_mut() {
        Some(t) => Some(t.tick()),
        None => {
            slot.set(Some(Timer { ticks: 10 }));
            None
        }
    }
}

fn main() {
    main2();
    let mut slot: Option<Timer> = None;
    let mut p = Pin::new(&mut slot);
    println!("{:?}", poll(p.as_mut()));
    println!("{:?}", poll(p.as_mut()));
    println!("{:?}", poll(p.as_mut()));
    println!("{:?}", p.as_ref().as_pin_ref().map(|t| t.ticks));
    println!("{:?}", slot);
}


fn put_slot(mut slot: Pin<&mut Option<u32>>) {
    slot.set(Some(7));
}

fn put2(slot: &mut Option<u32>) {
    *slot = Some(8);
}

fn main2() {
    let mut slot: Option<u32> = None;
    put_slot(Pin::new(&mut slot));
    println!("{:?}", slot);
    let mut p = Pin::new(&mut slot);
    put2(p.as_mut().get_mut());
    println!("{:?}", slot);
    let mut q = Pin::new(&mut slot);
    let r = q.as_mut();
    put_slot(r);
    println!("{:?}", slot);
}
