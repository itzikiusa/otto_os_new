
    mem_n       SimpleAggregateFunction(sum, UInt64),
    mem_sum     SimpleAggregateFunction(sum, Float64),
    mem_max     SimpleAggregateFunction(max, Float64),
    mem_last    SimpleAggregateFunction(max, Tuple(DateTime, Float64)),
    req         SimpleAggregateFunction(sum, Float64),
    err         SimpleAggregateFunction(sum, Float64),
    lat_sum     SimpleAggregateFunction(sum, Float64),
    lat_cnt     SimpleAggregateFunction(sum, Float64),
    hist        SimpleAggregateFunction(sumMap, Map(String, Float64))