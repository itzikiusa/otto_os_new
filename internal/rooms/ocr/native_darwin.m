//go:build darwin && cgo

#import <Foundation/Foundation.h>
#import <Vision/Vision.h>
#include <stdlib.h>
#include <string.h>

// All Objective-C objects die before this child returns. The parent owns and
// can terminate the process even while Vision performs a synchronous request.
int otto_room_recognize(const void *bytes, size_t count, void **out, size_t *size) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:bytes length:count];
        VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithData:data options:@{}];
        VNRecognizeTextRequest *request = [[VNRecognizeTextRequest alloc] init];
        request.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
        request.usesLanguageCorrection = NO;
        request.preferBackgroundProcessing = YES;
        NSError *error = nil;
        BOOL ok = [handler performRequests:@[request] error:&error];
        if (!ok) { [request release]; [handler release]; return 0; }
        NSMutableData *text = [NSMutableData data];
        for (VNRecognizedTextObservation *observation in request.results) {
            VNRecognizedText *candidate = [[observation topCandidates:1] firstObject];
            if (candidate == nil) continue;
            NSData *line = [candidate.string dataUsingEncoding:NSUTF8StringEncoding];
            if (text.length + line.length + 1 > 32768) break;
            [text appendData:line];
            const unsigned char newline = '\n';
            [text appendBytes:&newline length:1];
        }
        *size = text.length;
        *out = malloc(text.length ? text.length : 1);
        if (*out == NULL) { [request release]; [handler release]; return 0; }
        if (text.length) memcpy(*out, text.bytes, text.length);
        [request release]; [handler release];
        return 1;
    }
}
