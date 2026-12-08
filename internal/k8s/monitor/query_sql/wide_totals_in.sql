SELECT {cols}, sum(n) AS n, {pods} AS pods, sum(mem_n) AS mem_n, sum(mem_sum) AS mem_sum,
                max(mem_max) AS mem_max, toUnixTimestamp(tupleElement(max(mem_last), 1)) AS last_mem_ts,
                tupleElement(max(mem_last), 2) AS last_mem, sum(req) AS req, sum(err) AS err,
                sum(lat_sum) AS lat_sum, sum(lat_cnt) AS lat_cnt, sumMap(hist) AS hist
         FROM {table} WHERE {time}{filter}
         GROUP BY {cols}