SELECT {cols},
                if(sumIf(delta, is_count) > 0, 1000 * sumIf(delta, NOT is_count) / sumIf(delta, is_count), 0) AS avg_ms
         FROM (
           SELECT {cols}, metric IN ({counts}) AS is_count, delta FROM ({inner})
         ) GROUP BY {cols}