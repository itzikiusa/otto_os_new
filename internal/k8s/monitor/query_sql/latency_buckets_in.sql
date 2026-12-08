SELECT {cols}, lb['le'] AS le, sum(delta) AS delta
         FROM ({inner}) GROUP BY {cols}, le