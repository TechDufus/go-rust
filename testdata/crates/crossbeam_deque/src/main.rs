use crossbeam_deque::{Injector, Steal, Stealer, Worker};

fn main() {
    let w = Worker::new_fifo();
    for i in 0..5 {
        w.push(i);
    }
    let s: Stealer<i32> = w.stealer();
    println!("{:?} {:?} {}", w.pop(), s.steal(), w.len());
    println!("{}", s.steal().is_success());

    let lifo = Worker::new_lifo();
    for i in 0..5 {
        lifo.push(i);
    }
    println!("{:?} {:?}", lifo.pop(), lifo.stealer().steal());
    println!("{}", lifo.is_empty());

    let inj = Injector::new();
    for i in 10..20 {
        inj.push(i);
    }
    println!("{} {:?}", inj.len(), inj.steal());
    let dest = Worker::new_fifo();
    let first = inj.steal_batch_and_pop(&dest);
    println!("{:?} dest_len={} inj_len={}", first, dest.len(), inj.len());
    let mut drained = Vec::new();
    while let Some(x) = dest.pop() {
        drained.push(x);
    }
    println!("{:?}", drained);
    loop {
        match inj.steal() {
            Steal::Success(v) => print!("{} ", v),
            Steal::Empty => break,
            Steal::Retry => continue,
        }
    }
    println!();
    let e: Steal<i32> = Steal::Empty;
    println!("{} {}", e.is_empty(), e.or_else(|| Steal::Success(9)).success().unwrap());

    let total: i32 = std::thread::scope(|sc| {
        let w = Worker::new_fifo();
        for i in 1..=100 {
            w.push(i);
        }
        let st = w.stealer();
        let h = sc.spawn(move || {
            let mut sum = 0;
            loop {
                match st.steal() {
                    Steal::Success(v) => sum += v,
                    Steal::Empty => break,
                    Steal::Retry => {}
                }
            }
            sum
        });
        h.join().unwrap()
    });
    println!("{}", total);
}
