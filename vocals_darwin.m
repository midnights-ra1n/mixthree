#import <Foundation/Foundation.h>
#import <SoundAnalysis/SoundAnalysis.h>

@interface VocalObserver : NSObject <SNResultsObserving>
@property NSMutableData *spans;
@end

@implementation VocalObserver
- (void)request:(id<SNRequest>)request didProduceResult:(id<SNResult>)result {
	SNClassificationResult *r = (SNClassificationResult *)result;
	double level = 0;
	for (NSString *label in @[ @"singing", @"rapping", @"speech", @"choir_singing" ]) {
		SNClassification *c = [r classificationForIdentifier:label];
		if (c) level = MAX(level, c.confidence);
	}
	float v[3] = {
		CMTimeGetSeconds(r.timeRange.start),
		CMTimeGetSeconds(CMTimeRangeGetEnd(r.timeRange)),
		level,
	};
	[self.spans appendBytes:v length:sizeof v];
}
@end

int vocalSpans(const char *path, float **out) {
	@autoreleasepool {
		NSError *err = nil;
		NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
		SNAudioFileAnalyzer *an = [[SNAudioFileAnalyzer alloc] initWithURL:url error:&err];
		if (!an) return 0;
		SNClassifySoundRequest *req = [[SNClassifySoundRequest alloc] initWithClassifierIdentifier:SNClassifierIdentifierVersion1 error:&err];
		if (!req) return 0;
		req.windowDuration = CMTimeMakeWithSeconds(1.5, 48000);
		req.overlapFactor = 0.5;
		VocalObserver *obs = [VocalObserver new];
		obs.spans = [NSMutableData data];
		if (![an addRequest:req withObserver:obs error:&err]) return 0;
		[an analyze];
		*out = malloc(obs.spans.length);
		memcpy(*out, obs.spans.bytes, obs.spans.length);
		return (int)(obs.spans.length / (3 * sizeof(float)));
	}
}
