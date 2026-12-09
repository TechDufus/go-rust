use crossbeam::channel::{bounded, unbounded};
use crossbeam::thread;

fn main() {
    let (tx, rx) = unbounded();
    thread::scope(|s| {
        for i in 0..4 {
            let tx = tx.clone();
            s.spawn(move |_| tx.send(i * 10).unwrap());
        }
    })
    .unwrap();
    drop(tx);
    let mut got: Vec<i32> = rx.iter().collect();
    got.sort();
    println!("{:?}", got);
    let (btx, brx) = bounded(1);
    let data = vec![1, 2, 3];
    let total = thread::scope(|s| {
        let h = s.spawn(|_| data.iter().sum::<i32>());
        btx.send("hi").unwrap();
        h.join().unwrap()
    })
    .unwrap();
    println!("{} {:?} {:?}", total, brx.recv(), brx.try_recv().is_err());
}
