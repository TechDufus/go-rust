use std::thread;
use std::time::{Duration, Instant};

fn main() {
    let d = Duration::from_millis(1500);
    println!("{:?}", d);
    println!("{:?}", Duration::from_millis(250));
    println!("{:?}", Duration::from_secs(3));
    println!("{:?}", Duration::from_micros(1500));
    println!("{:?}", Duration::from_nanos(42));
    println!("{:?}", Duration::from_secs_f64(2.5));
    println!("{:?}", Duration::new(5, 30));
    println!("{:?}", Duration::ZERO);
    println!("{} {} {}", d.as_secs(), d.as_millis(), d.subsec_millis());
    println!("{} {}", d.as_secs_f64(), d.as_secs_f32());
    println!("{:?}", d + Duration::from_millis(600));
    println!("{:?}", d - Duration::from_millis(500));
    println!("{:?}", d * 3);
    println!("{:?}", d / 2);
    println!("{:?}", d.checked_sub(Duration::from_secs(2)));
    println!("{:?}", d.saturating_sub(Duration::from_secs(2)));
    println!("{}", d > Duration::from_secs(1));
    println!("{:?}", Duration::from_millis(1).cmp(&Duration::from_micros(1000)));
    println!("{:.2?}", Duration::from_micros(1234567));
    println!("{:?}", Duration::MAX.as_secs());
    println!("{:?}", d.mul_f64(1.5));
    println!("{}", Duration::from_secs(1).is_zero());
    let total: Duration = [Duration::from_millis(100), Duration::from_millis(200)].iter().sum();
    println!("{:?}", total);

    let start = Instant::now();
    thread::sleep(Duration::from_millis(30));
    let el = start.elapsed();
    println!("elapsed >= 30ms: {}", el >= Duration::from_millis(30));
    println!("elapsed < 5s: {}", el < Duration::from_secs(5));
    let later = Instant::now();
    println!("monotonic: {}", later >= start);
    println!("duration_since ok: {}", later.duration_since(start) >= Duration::from_millis(30));
    let t2 = start + Duration::from_secs(1);
    println!("{:?}", t2 - start);
    println!("{:?}", t2.checked_duration_since(start));
    println!("{:?}", start.checked_duration_since(t2));
    println!("{:?}", start.saturating_duration_since(t2));
}
